// Package ssm provides an in-memory mock implementation of AWS Systems Manager
// (SSM) Parameter Store.
//
// This is the Layer-3 driver implementation. The portable Layer-1 wrapper that
// adds recording/metrics/rate-limiting/error-injection/latency lives in the
// module-root parameterstore package (parameterstore/parameterstore.go).
//
// When a KMS backend is wired (SetKMSCrypto), a SecureString parameter's value
// is encrypted through real KMS: PutParameter stores genuine ciphertext,
// GetParameter/GetParameters with WithDecryption=true return the decrypted
// value, and WithDecryption=false returns the opaque ciphertext blob (matching
// AWS). Its KeyId is recorded and round-tripped (defaulting to alias/aws/ssm),
// and a disabled/deleted key makes a decrypting read fail. String/StringList
// values are never encrypted. Without KMS wired (library fallback) values are
// stored verbatim and WithDecryption is a no-op.
package ssm

import (
	"context"
	"encoding/base64"
	stderrors "errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

// Compile-time check that Mock implements driver.ParameterStore.
var _ driver.ParameterStore = (*Mock)(nil)

// version is a single stored revision of a parameter.
type version struct {
	value          string
	typ            string
	dataType       string
	version        int64
	lastModified   string
	labels         []string
	keyID          string
	allowedPattern string
	// policies are the parameter policies in force for this version. A
	// version that did not resend policies shares the previous slice.
	policies []*policy
}

// paramData holds all versions and current metadata for a parameter name.
type paramData struct {
	name        string
	description string
	tier        string
	versions    []*version
	latest      int64
	tags        map[string]string
}

// editParam runs fn on a clone of pd's stored parameter under the store's
// lock; the clone replaces the stored parameter when fn succeeds. A stored
// parameter is never edited in place.
func (m *Mock) editParam(pd *paramData, fn func(*paramData) error) error {
	found, err := m.params.Mutate(pd.name, func(p **paramData) error { return fn(*p) })
	if !found {
		return errors.Newf(errors.NotFound, "parameter %q not found", pd.name)
	}

	return err
}

// KMSCrypto is the KMS seam SSM uses to encrypt SecureString values. Encrypt
// seals a value under a resolved key; Decrypt reverses it, surfacing a
// disabled/deleted key as an error. The kmscrypto.Envelope adapter satisfies it.
type KMSCrypto interface {
	Encrypt(ctx context.Context, keyID string, plaintext []byte) ([]byte, error)
	Decrypt(ctx context.Context, ciphertext []byte) ([]byte, error)
}

// Mock is an in-memory mock implementation of SSM Parameter Store.
type Mock struct {
	params *memstore.Store[*paramData]
	// commands holds every Run Command send, keyed by command id. cmdMu
	// guards the records' mutable fields.
	commands         *memstore.Store[*commandRecord]
	cmdMu            sync.RWMutex
	instanceResolver InstanceResolver
	// outputStore, when wired, receives Run Command output for commands that
	// name an S3 bucket.
	outputStore OutputStore
	// kmsCrypto, when wired via SetKMSCrypto, encrypts SecureString values through
	// real KMS. Nil stores them verbatim (library plaintext fallback).
	kmsCrypto KMSCrypto
	// events publishes Parameter Store change events to the EventBridge
	// default bus; inactive until wired by the provider.
	events awsevents.Emitter
	opts   *config.Options
	// settings holds the Parameter Store service settings.
	settings *serviceSettings
	// documents holds customer SSM documents and catalog the read-only
	// AWS-owned ones. docMu guards every document's fields.
	documents *memstore.Store[*document]
	catalog   map[string]*document
	docMu     sync.RWMutex
}

// SetKMSCrypto wires the KMS backend so SecureString values are encrypted at
// rest and decrypted on read when WithDecryption is set.
func (m *Mock) SetKMSCrypto(c KMSCrypto) {
	m.kmsCrypto = c
}

// sealValue encrypts a SecureString value under keyID, returning a base64
// ciphertext blob (the opaque form AWS returns when WithDecryption is false).
// Non-secure types and the no-KMS fallback return the value unchanged.
func (m *Mock) sealValue(ctx context.Context, effectiveType, keyID, plaintext string) (string, error) {
	if effectiveType != driver.TypeSecureString || m.kmsCrypto == nil {
		return plaintext, nil
	}

	blob, err := m.kmsCrypto.Encrypt(ctx, keyID, []byte(plaintext))
	if err != nil {
		// Whatever KMS failure prevented sealing (disabled/deleted key, etc.),
		// real Parameter Store surfaces it as the distinct InvalidKeyId client
		// error, not a 500 that leaks the underlying KMS message.
		return "", driver.ErrInvalidKeyID
	}

	return base64.StdEncoding.EncodeToString(blob), nil
}

// revealValue is the read-side inverse of sealValue. A SecureString is decrypted
// only when WithDecryption is set and KMS is wired; otherwise the stored form
// (opaque ciphertext, or plaintext in the fallback) is returned as-is.
func (m *Mock) revealValue(ctx context.Context, v *version, withDecryption bool) (string, error) {
	if v.typ != driver.TypeSecureString || m.kmsCrypto == nil || !withDecryption {
		return v.value, nil
	}

	blob, err := base64.StdEncoding.DecodeString(v.value)
	if err != nil {
		return "", errors.New(errors.InvalidArgument, "invalid encrypted parameter value")
	}

	plaintext, err := m.kmsCrypto.Decrypt(ctx, blob)
	if err != nil {
		// Mirrors sealValue: a disabled/deleted key (or any other KMS unwrap
		// failure) is reported as InvalidKeyId, matching real Parameter Store's
		// documented GetParameter/GetParameters/GetParametersByPath/
		// GetParameterHistory error shape instead of a generic 500.
		return "", driver.ErrInvalidKeyID
	}

	return string(plaintext), nil
}

// New creates a new SSM Parameter Store mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		params:    memstore.New[*paramData](),
		commands:  memstore.New[*commandRecord](),
		opts:      opts,
		settings:  newServiceSettings(opts.Clock.Now()),
		documents: memstore.New[*document](),
		catalog:   loadCatalog(),
	}
}

func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(time.RFC3339)
}

// arn builds the ARN for a parameter. AWS uses "parameter" + the name (which
// begins with "/" for hierarchical names), joined without a separating slash.
func (m *Mock) arn(name string) string {
	return idgen.AWSARN("ssm", m.opts.Region, m.opts.AccountID, "parameter"+ensureLeadingSlash(name))
}

// ensureLeadingSlash normalizes a name so hierarchical ARNs render like
// "parameter/a/b" while flat names render like "parameter/flat".
func ensureLeadingSlash(name string) string {
	if strings.HasPrefix(name, "/") {
		return name
	}

	return "/" + name
}

// validType reports whether t is one of the parameter types AWS accepts.
func validType(t string) bool {
	switch t {
	case driver.TypeString, driver.TypeStringList, driver.TypeSecureString:
		return true
	default:
		return false
	}
}

// defaultType returns t when it is a recognized type, and String otherwise —
// used only for an omitted (empty) type, which defaults to String. An
// explicitly invalid type is rejected earlier by PutParameter.
func defaultType(t string) string {
	if validType(t) {
		return t
	}

	return driver.TypeString
}

// resolveKeyID validates and resolves the KMS KeyId for a parameter of the
// given effective type. KeyId is only valid for SecureString: supplying it for
// a String/StringList is rejected. An omitted KeyId on a SecureString defaults
// to the AWS-managed key alias/aws/ssm.
func resolveKeyID(effectiveType, keyID string) (string, error) {
	if effectiveType != driver.TypeSecureString {
		if keyID != "" {
			return "", driver.ErrKeyIDOnNonSecure
		}

		return "", nil
	}

	if keyID == "" {
		return driver.DefaultSecureStringKeyID, nil
	}

	return keyID, nil
}

// resolveOverwriteKeyID is resolveKeyID for an overwrite. An omitted KeyId on
// a SecureString keeps the key of the latest version, so a value-only update
// does not move the parameter to alias/aws/ssm.
func resolveOverwriteKeyID(effectiveType, keyID, prevKeyID string) (string, error) {
	if keyID == "" && effectiveType == driver.TypeSecureString && prevKeyID != "" {
		return prevKeyID, nil
	}

	return resolveKeyID(effectiveType, keyID)
}

// validateAllowedPattern checks that value satisfies pattern. An empty pattern
// is a no-op. A pattern that is not a valid regexp is rejected, as is a value
// that does not match it — matching real Parameter Store validation.
func validateAllowedPattern(pattern, value string) error {
	if pattern == "" {
		return nil
	}

	re, err := regexp.Compile(pattern)
	if err != nil {
		return driver.ErrInvalidAllowedPattern
	}

	if !re.MatchString(value) {
		return driver.ErrValuePatternMismatch
	}

	return nil
}

// resolveOverwriteType decides the type of a new version appended to an existing
// parameter. A type isn't required when updating: omitting it retains the
// existing type (a SecureString stays SecureString). Specifying a type that
// differs from the existing one is rejected — real Parameter Store returns
// HierarchyTypeMismatchException.
func resolveOverwriteType(existing *paramData, requested string) (string, error) {
	existingType := defaultType("")
	if cur, ok := existing.versionByNumber(existing.latest); ok {
		existingType = cur.typ
	}

	if requested == "" {
		return existingType, nil
	}

	if newType := defaultType(requested); newType == existingType {
		return newType, nil
	}

	return "", driver.ErrTypeMismatch
}

// Parameter name limits, per the PutParameter API reference. The name you
// specify, plus the ARN prefix before it, can be at most 1011 characters.
const (
	maxParameterNameLength = 2048
	maxNameWithARNLength   = 1011
	maxHierarchyLevels     = 15
	maxNamesPerBatch       = 10
)

var parameterNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

// defaultDataType is the DataType a parameter gets when none is sent.
const defaultDataType = "text"

// Parameter tiers, matching AWS SSM Parameter Store.
const (
	tierStandard    = "Standard"
	tierAdvanced    = "Advanced"
	tierIntelligent = "Intelligent-Tiering"
)

// resolveTier resolves a requested tier. Intelligent-Tiering picks Advanced
// when the parameter needs it (policies, or a value over the Standard limit)
// and Standard otherwise. A resolved Standard tier can't carry policies.
func resolveTier(requested, value string, hasPolicies bool) (string, error) {
	tier := requested
	if tier == tierIntelligent {
		tier = tierStandard
		if hasPolicies || len(value) > driver.StandardTierMaxValueBytes {
			tier = tierAdvanced
		}
	}

	if tier == tierStandard && hasPolicies {
		return "", driver.ErrPoliciesRequireAdvanced
	}

	return tier, nil
}

// resolveOverwriteTier decides the tier of a new version appended to an
// existing parameter. A tier isn't required when updating: omitting it
// retains the existing tier, rather than resetting to Standard. Explicitly
// requesting Standard on a parameter that is currently Advanced is rejected.
// Real Parameter Store never lets an Advanced parameter revert to Standard,
// so Intelligent-Tiering keeps an Advanced parameter Advanced.
func resolveOverwriteTier(existing *paramData, requested, value string, hasPolicies bool) (string, error) {
	existingTier := existing.tier
	if existingTier == "" {
		existingTier = tierStandard
	}

	if requested == "" {
		requested = existingTier
	}

	if existingTier == tierAdvanced && requested == tierStandard {
		return "", driver.ErrCannotRevertTier
	}

	if existingTier == tierAdvanced && requested == tierIntelligent {
		requested = tierAdvanced
	}

	return resolveTier(requested, value, hasPolicies)
}

// maxValueBytes is the value-size limit for tier: 8 KB for Advanced (and for
// Intelligent-Tiering, which self-selects up to the Advanced ceiling), 4 KB
// for Standard (the default when Tier is omitted).
func maxValueBytes(tier string) int {
	if tier == tierAdvanced {
		return driver.AdvancedTierMaxValueBytes
	}

	return driver.StandardTierMaxValueBytes
}

// validateValueSize rejects a Value that exceeds tier's size limit, matching
// real Parameter Store's ValidationException instead of silently accepting
// (or silently truncating) an over-limit value.
func validateValueSize(tier, value string) error {
	if len(value) > maxValueBytes(tier) {
		return driver.ErrValueTooLarge
	}

	return nil
}

// validateParameterName rejects a Name whose leading path segment (after
// stripping an optional leading "/") is "aws" or "ssm" (case-insensitive).
// Real Parameter Store reserves that namespace for AWS-published parameters
// and rejects a customer PutParameter there with ValidationException.
//
// It also applies the name format rules. A name is 1 to 2048 characters of
// [a-zA-Z0-9_.-] plus "/" as the hierarchy separator, and has at most 15
// levels. Deeper names get their own error code.
func validateParameterName(name string) error {
	lower := strings.ToLower(strings.TrimPrefix(name, "/"))

	if strings.HasPrefix(lower, "aws") || strings.HasPrefix(lower, "ssm") {
		return driver.ErrReservedNamePrefix
	}

	if len(name) > maxParameterNameLength || !parameterNamePattern.MatchString(name) {
		return errors.New(errors.InvalidArgument,
			`Parameter name: can't be prefixed with "aws" or "ssm" (case-insensitive). `+
				"If formed as a path, it can consist of sub-paths divided by slash symbol; "+
				"each sub-path can be formed as a mix of letters, numbers and the following 3 symbols .-_")
	}

	// A name in a hierarchy must start with "/".
	if strings.Contains(name, "/") && !strings.HasPrefix(name, "/") {
		return driver.ErrNameNotFullyQualified
	}

	if strings.Count(strings.TrimPrefix(name, "/"), "/")+1 > maxHierarchyLevels {
		return driver.ErrHierarchyLevelLimit
	}

	return nil
}

// validateNameWithARN applies the 1011-character limit, which counts the ARN
// prefix (arn:aws:ssm:<region>:<account>:parameter/) as part of the name.
func (m *Mock) validateNameWithARN(name string) error {
	if len(m.arn(name)) > maxNameWithARNLength {
		return errors.Newf(errors.InvalidArgument,
			"Parameter name must be %d characters or fewer, including the ARN prefix.", maxNameWithARNLength)
	}

	return nil
}

// validateNamesBatch applies the GetParameters and DeleteParameters limit of
// 1 to 10 names per call.
func validateNamesBatch(names []string) error {
	switch {
	case len(names) < 1:
		return errors.New(errors.InvalidArgument,
			"1 validation error detected: Value '[]' at 'names' failed to satisfy constraint: "+
				"Member must have length greater than or equal to 1")
	case len(names) > maxNamesPerBatch:
		return errors.Newf(errors.InvalidArgument,
			"1 validation error detected: Value '[%s]' at 'names' failed to satisfy constraint: "+
				"Member must have length less than or equal to %d", strings.Join(names, ", "), maxNamesPerBatch)
	}

	return nil
}

// validatePutParameter checks the tier-independent PutParameter inputs (name,
// Overwrite/Tags conflict, Type, and AllowedPattern) up front, before any store
// lookup or tier resolution. Value size is validated separately once the tier
// is known.
//
//nolint:gocritic // hugeParam: mirrors the PutParameter signature.
func validatePutParameter(cfg driver.PutConfig) error {
	if cfg.Name == "" {
		return errors.New(errors.InvalidArgument, "parameter name is required")
	}

	if err := validateParameterName(cfg.Name); err != nil {
		return err
	}

	if cfg.Overwrite && len(cfg.Tags) > 0 {
		return driver.ErrTagsWithOverwrite
	}

	// An explicitly set Type must be one AWS recognizes; an unrecognized value
	// is rejected (UnsupportedParameterType) rather than coerced to String. An
	// omitted Type is allowed here: it defaults to String on create and retains
	// the existing type on Overwrite.
	if cfg.Type != "" && !validType(cfg.Type) {
		return driver.ErrUnsupportedType
	}

	// AllowedPattern (if set) must be a valid regexp and the Value must match it.
	// This is independent of the parameter type, so validate it up front.
	if err := validateAllowedPattern(cfg.AllowedPattern, cfg.Value); err != nil {
		return err
	}

	return nil
}

// PutParameter creates a new parameter or, when Overwrite is set, appends a new
// version to an existing one.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) PutParameter(ctx context.Context, cfg driver.PutConfig) (int64, string, error) {
	// The service removes spaces at the start or end of a name. Inner spaces
	// still fail the name check.
	cfg.Name = strings.Trim(cfg.Name, " ")

	ver, tier, err := m.putParameter(ctx, cfg)
	if err != nil {
		return 0, "", err
	}

	operation := opUpdate
	if ver == 1 {
		operation = opCreate
	}

	m.emitParameterChange(ctx, operation, cfg.Name)

	return ver, tier, nil
}

// putParameter is PutParameter's core, without event emission, so the
// create-race retry in createParameter does not publish twice.
//
//nolint:gocritic // hugeParam: mirrors the PutParameter interface signature.
func (m *Mock) putParameter(ctx context.Context, cfg driver.PutConfig) (int64, string, error) {
	if err := validatePutParameter(cfg); err != nil {
		return 0, "", err
	}

	if err := m.validateNameWithARN(cfg.Name); err != nil {
		return 0, "", err
	}

	now := m.now()

	var sent []*policy

	if cfg.Policies != nil {
		parsed, err := parsePolicies(*cfg.Policies, m.opts.Clock.Now(), true)
		if err != nil {
			return 0, "", err
		}

		sent = parsed
	}

	// An expired parameter is gone, so the put creates it again.
	m.evaluateNamedPolicies(ctx, cfg.Name)

	if existing, ok := m.params.Get(cfg.Name); ok {
		ver, tier, err := m.overwriteParameter(ctx, existing, &cfg, sent, now)
		if !stderrors.Is(err, errExpiredDuringWrite) {
			return ver, tier, err
		}

		// The parameter expired after it was read. It is gone from the store,
		// so the write goes ahead as a create.
	}

	dataType := cfg.DataType
	if dataType == "" {
		dataType = defaultDataType
	}

	requested := cfg.Tier
	if requested == "" {
		requested = m.settings.defaultTier()
	}

	tier, err := resolveTier(requested, cfg.Value, len(sent) > 0)
	if err != nil {
		return 0, "", err
	}

	if err := validateValueSize(tier, cfg.Value); err != nil {
		return 0, "", err
	}

	return m.createParameter(ctx, &cfg, sent, tier, dataType, now)
}

// overwriteParameter appends a new version to an existing parameter (the
// Overwrite path). Overwrite without the flag is rejected, and changing the
// type is rejected via resolveOverwriteType. Fields the request leaves out
// (Description, KeyId, DataType) keep their stored values, as Terraform relies
// on when it sends only what changed. The value is sealed with KMS before the
// store is locked; a write that lands in between makes the plan stale, and the
// overwrite is worked out again from the new version.
func (m *Mock) overwriteParameter(
	ctx context.Context, existing *paramData, cfg *driver.PutConfig, sent []*policy, now string,
) (ver int64, assignedTier string, err error) {
	for {
		plan, err := m.planOverwrite(ctx, existing, cfg, sent)
		if err != nil {
			return 0, "", err
		}

		stale := false

		found, editErr := m.params.Mutate(existing.name, func(p **paramData) error {
			if (*p).latest != plan.base {
				stale = true

				return errStaleOverwrite
			}

			plan.apply(*p, cfg, now)

			return nil
		})
		if !found {
			// A policy expired the parameter after it was read.
			return 0, "", errExpiredDuringWrite
		}

		if !stale {
			if editErr != nil {
				return 0, "", editErr
			}

			return plan.base + 1, plan.tier, nil
		}

		if existing, found = m.params.Get(existing.name); !found {
			return 0, "", errExpiredDuringWrite
		}
	}
}

// errStaleOverwrite aborts an overwrite whose plan was worked out from an
// earlier version. It never leaves overwriteParameter.
var errStaleOverwrite = stderrors.New("parameter changed while its value was sealed")

// overwritePlan is the version an overwrite appends, worked out from the
// stored version base.
type overwritePlan struct {
	base     int64
	value    string
	typ      string
	dataType string
	keyID    string
	tier     string
	policies []*policy
}

// planOverwrite validates an overwrite of existing and seals its value.
// existing is a shared read: it is only read.
func (m *Mock) planOverwrite(
	ctx context.Context, existing *paramData, cfg *driver.PutConfig, sent []*policy,
) (*overwritePlan, error) {
	if !cfg.Overwrite {
		return nil, errors.Newf(errors.AlreadyExists,
			"parameter %q already exists; set Overwrite to update it", cfg.Name)
	}

	newType, err := resolveOverwriteType(existing, cfg.Type)
	if err != nil {
		return nil, err
	}

	policies, prevKeyID, dataType := keptAttrs(existing, cfg, sent)

	tier, err := resolveOverwriteTier(existing, cfg.Tier, cfg.Value, len(policies) > 0)
	if err != nil {
		return nil, err
	}

	if sizeErr := validateValueSize(tier, cfg.Value); sizeErr != nil {
		return nil, sizeErr
	}

	keyID, err := resolveOverwriteKeyID(newType, cfg.KeyID, prevKeyID)
	if err != nil {
		return nil, err
	}

	storedValue, err := m.sealValue(ctx, newType, keyID, cfg.Value)
	if err != nil {
		return nil, err
	}

	// The parameter changed, so a kept NoChangeNotification starts over.
	if cfg.Policies == nil {
		resetNoChange(policies)
	}

	return &overwritePlan{
		base: existing.latest, value: storedValue, typ: newType, dataType: dataType,
		keyID: keyID, tier: tier, policies: policies,
	}, nil
}

// keptAttrs returns what an overwrite takes from the current version unless
// the request sets it: the policies, the KMS key and the data type. Kept
// policies are copied, so earlier versions keep their own status.
func keptAttrs(existing *paramData, cfg *driver.PutConfig, sent []*policy) (policies []*policy, prevKeyID, dataType string) {
	policies, dataType = sent, defaultDataType

	if cur, ok := existing.versionByNumber(existing.latest); ok {
		if cfg.Policies == nil {
			policies = clonePolicies(cur.policies)
		}

		prevKeyID, dataType = cur.keyID, cur.dataType
	}

	if cfg.DataType != "" {
		dataType = cfg.DataType
	}

	return policies, prevKeyID, dataType
}

// apply appends the planned version to pd, a clone being edited.
func (o *overwritePlan) apply(pd *paramData, cfg *driver.PutConfig, now string) {
	next := o.base + 1
	pd.versions = append(pd.versions, &version{
		value:          o.value,
		typ:            o.typ,
		dataType:       o.dataType,
		version:        next,
		lastModified:   now,
		keyID:          o.keyID,
		allowedPattern: cfg.AllowedPattern,
		policies:       o.policies,
	})
	pd.latest = next
	pd.tier = o.tier

	if cfg.Description != "" || cfg.DescriptionSet {
		pd.description = cfg.Description
	}
}

// createParameter stores a brand-new parameter (version 1) with its tags.
func (m *Mock) createParameter(
	ctx context.Context, cfg *driver.PutConfig, policies []*policy, tier, dataType, now string,
) (ver int64, assignedTier string, err error) {
	newType := defaultType(cfg.Type)

	keyID, err := resolveKeyID(newType, cfg.KeyID)
	if err != nil {
		return 0, "", err
	}

	storedValue, err := m.sealValue(ctx, newType, keyID, cfg.Value)
	if err != nil {
		return 0, "", err
	}

	pd := &paramData{
		name:        cfg.Name,
		description: cfg.Description,
		tier:        tier,
		latest:      1,
		versions: []*version{{
			value:          storedValue,
			typ:            newType,
			dataType:       dataType,
			version:        1,
			lastModified:   now,
			keyID:          keyID,
			allowedPattern: cfg.AllowedPattern,
			policies:       policies,
		}},
		tags: copyTags(cfg.Tags),
	}

	// SetIfAbsent guards against a concurrent create racing between Get and Set.
	if !m.params.SetIfAbsent(cfg.Name, pd) {
		// Lost the race: retry as an overwrite path only if allowed.
		if !cfg.Overwrite {
			return 0, "", errors.Newf(errors.AlreadyExists,
				"parameter %q already exists; set Overwrite to update it", cfg.Name)
		}

		cfg.Overwrite = true

		return m.putParameter(ctx, *cfg)
	}

	return 1, tier, nil
}

// errExpiredDuringWrite tells putParameter that the record it was about to
// overwrite expired first. It never leaves the package.
var errExpiredDuringWrite = errors.New(errors.NotFound, "parameter expired during the write")

// resolveSelector splits a name of the form "name:selector" into its base name
// and selector (a version number or a label). An empty selector means latest.
func resolveSelector(name string) (base, selector string) {
	// Hierarchical names contain slashes but never a colon in the path itself,
	// so the last colon (if any) introduces a version/label selector.
	if i := strings.LastIndex(name, ":"); i >= 0 {
		return name[:i], name[i+1:]
	}

	return name, ""
}

// pick returns the version matching the selector (empty = latest, numeric =
// version, otherwise a label).
func (pd *paramData) pick(selector string) (*version, bool) {
	if selector == "" {
		return pd.versionByNumber(pd.latest)
	}

	if n, err := strconv.ParseInt(selector, 10, 64); err == nil {
		return pd.versionByNumber(n)
	}

	for _, v := range pd.versions {
		for _, l := range v.labels {
			if l == selector {
				return v, true
			}
		}
	}

	return nil, false
}

func (pd *paramData) versionByNumber(n int64) (*version, bool) {
	for _, v := range pd.versions {
		if v.version == n {
			return v, true
		}
	}

	return nil, false
}

func (m *Mock) toParameter(
	ctx context.Context, pd *paramData, v *version, selector string, withDecryption bool,
) (driver.Parameter, error) {
	name := pd.name
	if selector != "" {
		name = pd.name + ":" + selector
	}

	value, err := m.revealValue(ctx, v, withDecryption)
	if err != nil {
		return driver.Parameter{}, err
	}

	return driver.Parameter{
		Name:         pd.name,
		Type:         v.typ,
		Value:        value,
		Version:      v.version,
		ARN:          m.arn(pd.name),
		DataType:     v.dataType,
		LastModified: v.lastModified,
		Selector:     selectorFor(name, pd.name),
	}, nil
}

// selectorFor renders the SDK's Selector response field: empty when no
// version/label was requested, otherwise ":<version-or-label>" — real
// Parameter Store includes the colon (e.g. ":2" or ":prod"), not just the
// bare version/label text.
func selectorFor(requested, base string) string {
	if requested == base {
		return ""
	}

	return ":" + strings.TrimPrefix(requested, base+":")
}

// GetParameter retrieves a single parameter by name, honoring an optional
// ":version" or ":label" selector suffix. For a SecureString, withDecryption=true
// returns the decrypted value; false returns the opaque ciphertext blob.
func (m *Mock) GetParameter(ctx context.Context, name string, withDecryption bool) (*driver.Parameter, error) {
	base, selector := resolveSelector(name)

	// AWS-published parameters are readable from every account without having
	// been put, so resolving one must not answer NotFound.
	m.ensurePublicParameter(base)
	m.evaluateNamedPolicies(ctx, base)

	pd, ok := m.params.Get(base)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "parameter %q not found", base)
	}

	v, ok := pd.pick(selector)
	if !ok {
		// Parameter exists but this version/label doesn't — distinct from the
		// parameter being absent, so the handler can return the specific
		// ParameterVersionNotFound wire error.
		return nil, driver.NewVersionNotFound(base, selector)
	}

	p, err := m.toParameter(ctx, pd, v, selector, withDecryption)
	if err != nil {
		return nil, err
	}

	return &p, nil
}

// GetParameters retrieves multiple parameters, reporting names that were not
// found (or whose selector did not resolve) as invalid rather than erroring.
func (m *Mock) GetParameters(
	ctx context.Context, names []string, withDecryption bool,
) ([]driver.Parameter, []string, error) {
	if err := validateNamesBatch(names); err != nil {
		return nil, nil, err
	}

	found := make([]driver.Parameter, 0, len(names))

	var invalid []string

	for _, name := range names {
		base, selector := resolveSelector(name)

		m.ensurePublicParameter(base)
		m.evaluateNamedPolicies(ctx, base)

		pd, ok := m.params.Get(base)
		if !ok {
			invalid = append(invalid, name)
			continue
		}

		v, ok := pd.pick(selector)
		if !ok {
			invalid = append(invalid, name)

			continue
		}

		p, err := m.toParameter(ctx, pd, v, selector, withDecryption)

		if err != nil {
			return nil, nil, err
		}

		found = append(found, p)
	}

	// Real GetParameters always returns Parameters in alphabetical order by
	// name, regardless of the order Names was requested in.
	sort.Slice(found, func(i, j int) bool { return found[i].Name < found[j].Name })

	return found, invalid, nil
}

// GetParametersByPath returns the latest version of every parameter under a
// hierarchical path. With Recursive false, only direct children are returned;
// with Recursive true, the whole subtree is returned.
func (m *Mock) GetParametersByPath(ctx context.Context, in driver.GetByPathInput) ([]driver.Parameter, error) {
	path := in.Path
	if path == "" {
		path = "/"
	}

	if !strings.HasPrefix(path, "/") {
		return nil, errors.New(errors.InvalidArgument, "path must begin with '/'")
	}

	if err := validateByPathFilters(in.ParameterFilters); err != nil {
		return nil, err
	}

	prefix := path
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	m.evaluateAllPolicies(ctx, m.opts.Clock.Now())

	var out []driver.Parameter

	for _, pd := range m.params.All() {
		p, matched, err := m.pathParameter(ctx, pd, prefix, &in)
		if err != nil {
			return nil, err
		}

		if matched {
			out = append(out, p)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// pathParameter renders pd's latest version for a GetParametersByPath result,
// reporting matched=false when pd is out of the path's scope or filtered out.
// SecureString values are decrypted only when in.WithDecryption is set.
func (m *Mock) pathParameter(
	ctx context.Context, pd *paramData, prefix string, in *driver.GetByPathInput,
) (param driver.Parameter, matched bool, err error) {
	if !strings.HasPrefix(pd.name, prefix) {
		return driver.Parameter{}, false, nil
	}

	// Non-recursive: only direct children (no further "/" in the remainder).
	if !in.Recursive && strings.Contains(strings.TrimPrefix(pd.name, prefix), "/") {
		return driver.Parameter{}, false, nil
	}

	v, ok := pd.versionByNumber(pd.latest)
	if !ok || !matchesByPathFilters(v, in.ParameterFilters) {
		return driver.Parameter{}, false, nil
	}

	param, err = m.toParameter(ctx, pd, v, "", in.WithDecryption)
	if err != nil {
		return driver.Parameter{}, false, err
	}

	return param, true, nil
}

// DeleteParameter removes a parameter and all its versions. A ":version"/
// ":label" selector is stripped first, matching the read paths — SSM has no
// per-version delete, so a selector addresses the base parameter.
func (m *Mock) DeleteParameter(ctx context.Context, name string) error {
	base, _ := resolveSelector(name)
	m.evaluateNamedPolicies(ctx, base)

	if !m.deleteParameter(ctx, base) {
		return errors.Newf(errors.NotFound, "parameter %q not found", base)
	}

	return nil
}

// deleteParameter removes one parameter, publishing its Delete change event.
// The event carries the parameter's type and description, so they are read
// before the record is dropped.
func (m *Mock) deleteParameter(ctx context.Context, base string) bool {
	pd, ok := m.params.Get(base)
	if !ok {
		return false
	}

	typ, description := pd.typeAndDescription()

	if !m.params.Delete(base) {
		return false
	}

	m.emitParameterChangeOf(ctx, opDelete, base, typ, description)

	return true
}

// DeleteParameters removes multiple parameters, returning the names deleted and
// the names that did not exist.
func (m *Mock) DeleteParameters(ctx context.Context, names []string) (deleted, invalid []string, err error) {
	if err := validateNamesBatch(names); err != nil {
		return nil, nil, err
	}

	for _, name := range names {
		base, _ := resolveSelector(name)
		if m.deleteParameter(ctx, base) {
			deleted = append(deleted, name)
		} else {
			invalid = append(invalid, name)
		}
	}

	return deleted, invalid, nil
}

// DescribeParameters lists metadata (no values) for all parameters.
func (m *Mock) DescribeParameters(ctx context.Context) ([]driver.ParameterMetadata, error) {
	// Run due policies first in their own pass, so expired parameters are
	// gone before the read pass below.
	m.evaluateAllPolicies(ctx, m.opts.Clock.Now())

	all := m.params.All()

	out := make([]driver.ParameterMetadata, 0, len(all))

	for _, pd := range all {
		if v, ok := pd.versionByNumber(pd.latest); ok {
			out = append(out, driver.ParameterMetadata{
				Name:             pd.name,
				Type:             v.typ,
				Description:      pd.description,
				Version:          pd.latest,
				ARN:              m.arn(pd.name),
				Tier:             pd.tier,
				DataType:         v.dataType,
				LastModified:     v.lastModified,
				LastModifiedUser: idgen.AWSARN("iam", "", m.opts.AccountID, "user/cloudemu"),
				KeyID:            v.keyID,
				AllowedPattern:   v.allowedPattern,
				Policies:         toDriverPolicies(v.policies),
			})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// GetParameterHistory returns every version of a parameter, oldest first.
// withDecryption controls SecureString decryption, mirroring GetParameter: when
// false each version's value is the opaque ciphertext blob.
func (m *Mock) GetParameterHistory(ctx context.Context, name string, withDecryption bool) ([]driver.Parameter, error) {
	m.evaluateNamedPolicies(ctx, name)

	pd, ok := m.params.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "parameter %q not found", name)
	}

	lastModifiedUser := idgen.AWSARN("iam", "", m.opts.AccountID, "user/cloudemu")

	out := make([]driver.Parameter, 0, len(pd.versions))
	for _, v := range pd.versions {
		value, err := m.revealValue(ctx, v, withDecryption)
		if err != nil {
			return nil, err
		}

		labels := append([]string(nil), v.labels...)
		out = append(out, driver.Parameter{
			Name:             pd.name,
			Type:             v.typ,
			Value:            value,
			Version:          v.version,
			ARN:              m.arn(pd.name),
			DataType:         v.dataType,
			LastModified:     v.lastModified,
			Labels:           labels,
			Description:      pd.description,
			Tier:             pd.tier,
			LastModifiedUser: lastModifiedUser,
			KeyID:            v.keyID,
			AllowedPattern:   v.allowedPattern,
			Policies:         toDriverPolicies(v.policies),
		})
	}

	return out, nil
}

// LabelParameterVersion attaches labels to a specific version (0 = latest),
// returning the version the labels were applied to and any labels rejected.
// A label attached to a new version is removed from any earlier version that held
// it, matching real SSM semantics.
func (m *Mock) LabelParameterVersion(
	ctx context.Context, name string, ver int64, labels []string,
) (labeled int64, invalid []string, err error) {
	m.evaluateNamedPolicies(ctx, name)

	pd, ok := m.params.Get(name)
	if !ok {
		return 0, nil, errors.Newf(errors.NotFound, "parameter %q not found", name)
	}

	err = m.editParam(pd, func(pd *paramData) error {
		var lerr error

		labeled, invalid, lerr = labelVersion(pd, ver, labels)

		return lerr
	})
	if err != nil {
		return 0, nil, err
	}

	if len(invalid) < len(labels) {
		m.emitParameterChange(ctx, opLabelParameterVersion, name)
	}

	return labeled, invalid, nil
}

// labelVersion is LabelParameterVersion's core. pd is a clone.
func labelVersion(pd *paramData, ver int64, labels []string) (labeled int64, invalid []string, err error) {
	if ver == 0 {
		ver = pd.latest
	}

	target, ok := pd.versionByNumber(ver)
	if !ok {
		return 0, nil, driver.NewVersionNotFound(pd.name, strconv.FormatInt(ver, 10))
	}

	for _, label := range labels {
		// Real SSM rejects labels that begin with a digit or with "aws"/"ssm"
		// (case-insensitive). Rejecting them here also prevents a numeric label
		// like "5" from being attached and then shadowed by version-number
		// resolution in pick().
		if !validLabel(label) {
			invalid = append(invalid, label)
			continue
		}

		// Detach the label from any other version first.
		for _, v := range pd.versions {
			if v == target {
				continue
			}

			v.labels = removeString(v.labels, label)
		}

		if !containsString(target.labels, label) {
			target.labels = append(target.labels, label)
		}
	}

	return ver, invalid, nil
}

// validLabel reports whether a parameter label is acceptable to real SSM: it
// must be non-empty, must not start with a digit, and must not start with
// "aws" or "ssm" (case-insensitive).
func validLabel(label string) bool {
	if label == "" {
		return false
	}

	if label[0] >= '0' && label[0] <= '9' {
		return false
	}

	lower := strings.ToLower(label)

	return !strings.HasPrefix(lower, "aws") && !strings.HasPrefix(lower, "ssm")
}

func containsString(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}

	return false
}

func removeString(ss []string, s string) []string {
	out := ss[:0]

	for _, x := range ss {
		if x != s {
			out = append(out, x)
		}
	}

	return out
}
