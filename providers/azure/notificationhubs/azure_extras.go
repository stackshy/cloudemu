package notificationhubs

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// sasKeyBytes is the length of a freshly generated Shared Access key.
const sasKeyBytes = 32

// Compile-time check that Mock implements the Azure-only optional surface.
var _ driver.AzureNotificationHubs = (*Mock)(nil)

const sasCompositeSep = "\x00"

// Rights of an authorization rule.
const (
	rightListen = "Listen"
	rightManage = "Manage"
	rightSend   = "Send"
)

// sasRuleKey builds the composite store key for a SAS rule.
func sasRuleKey(resourceKey, ruleName string) string {
	return topicKey(resourceKey) + sasCompositeSep + ruleName
}

// regKey builds the composite store key for a device registration.
func regKey(hubKey, registrationID string) string {
	return topicKey(hubKey) + sasCompositeSep + registrationID
}

// deterministicKey derives a stable base64 256-bit key from its inputs so
// repeated ListKeys calls return the same value without persisting the key at
// create time.
func deterministicKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, sasCompositeSep)))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// --- namespace SKU ---

const (
	skuFree     = "Free"
	skuBasic    = "Basic"
	skuStandard = "Standard"
)

func canonicalSKU(name string) (string, error) {
	switch {
	case strings.EqualFold(name, skuFree):
		return skuFree, nil
	case strings.EqualFold(name, skuBasic):
		return skuBasic, nil
	case strings.EqualFold(name, skuStandard):
		return skuStandard, nil
	default:
		return "", errors.Newf(errors.InvalidArgument,
			"SKU name '%s' is invalid. Allowed values are Free, Basic and Standard.", name)
	}
}

func checkRights(rights []string) ([]string, error) {
	if len(rights) == 0 {
		return nil, errors.New(errors.InvalidArgument, "at least one access right is required")
	}

	out := make([]string, len(rights))

	for i, right := range rights {
		switch {
		case strings.EqualFold(right, rightManage):
			out[i] = rightManage
		case strings.EqualFold(right, rightSend):
			out[i] = rightSend
		case strings.EqualFold(right, rightListen):
			out[i] = rightListen
		default:
			return nil, errors.Newf(errors.InvalidArgument,
				"Access right '%s' is invalid. Allowed values are Manage, Send and Listen.", right)
		}
	}

	return out, nil
}

// SetNamespaceMeta records the namespace SKU.
func (m *Mock) SetNamespaceMeta(_ context.Context, namespace string, meta driver.AzureNamespaceMeta) error {
	if namespace == "" {
		return errors.New(errors.InvalidArgument, "namespace is required")
	}

	if meta.SKU == "" {
		return errors.New(errors.InvalidArgument, "sku.name is required")
	}

	sku, err := canonicalSKU(meta.SKU)
	if err != nil {
		return err
	}

	meta.SKU = sku

	m.nsMeta.Set(topicKey(namespace), meta)

	return nil
}

// GetNamespaceMeta returns the namespace SKU, or a zero value when unset.
func (m *Mock) GetNamespaceMeta(_ context.Context, namespace string) (driver.AzureNamespaceMeta, error) {
	meta, ok := m.nsMeta.Get(topicKey(namespace))
	if !ok {
		return driver.AzureNamespaceMeta{}, nil
	}

	return meta, nil
}

// --- SAS authorization rules ---

// defaultSASRules returns the rules Azure creates with a namespace or a hub.
func defaultSASRules(topicName string) map[string][]string {
	if strings.Contains(topicName, hubSep) {
		return map[string][]string{
			"DefaultFullSharedAccessSignature":   {rightListen, rightManage, rightSend},
			"DefaultListenSharedAccessSignature": {rightListen},
		}
	}

	return map[string][]string{"RootManageSharedAccessKey": {rightListen, rightManage, rightSend}}
}

// seedDefaultRules adds the default rules a topic does not have yet.
func (m *Mock) seedDefaultRules(topicName string) {
	for name, rights := range defaultSASRules(topicName) {
		m.sasRules.SetIfAbsent(sasRuleKey(topicName, name), newSASRule(topicName, name, rights))
	}
}

func newSASRule(resourceKey, ruleName string, rights []string) driver.AzureSASRule {
	return driver.AzureSASRule{
		Rights:       rights,
		PrimaryKey:   deterministicKey(resourceKey, ruleName, "primary"),
		SecondaryKey: deterministicKey(resourceKey, ruleName, "secondary"),
	}
}

// PutSASRule creates or updates a Shared Access authorization rule. Keys are
// generated deterministically on first create and preserved on update.
func (m *Mock) PutSASRule(
	_ context.Context, resourceKey, ruleName string, rule driver.AzureSASRule,
) (driver.AzureSASRule, error) {
	if ruleName == "" {
		return driver.AzureSASRule{}, errors.New(errors.InvalidArgument, "authorization rule name is required")
	}

	rights, err := checkRights(rule.Rights)
	if err != nil {
		return driver.AzureSASRule{}, err
	}

	rule.Rights = rights

	m.mu.Lock()
	defer m.mu.Unlock()

	key := sasRuleKey(resourceKey, ruleName)

	if existing, ok := m.sasRules.Get(key); ok {
		existing.Rights = rule.Rights
		m.sasRules.Set(key, existing)

		return existing, nil
	}

	rule = newSASRule(resourceKey, ruleName, rule.Rights)
	m.sasRules.Set(key, rule)

	return rule, nil
}

// GetSASRule returns a Shared Access authorization rule.
func (m *Mock) GetSASRule(_ context.Context, resourceKey, ruleName string) (driver.AzureSASRule, error) {
	rule, ok := m.sasRules.Get(sasRuleKey(resourceKey, ruleName))
	if !ok {
		return driver.AzureSASRule{}, errors.Newf(errors.NotFound, "authorization rule %q not found", ruleName)
	}

	return rule, nil
}

// ListSASRules returns every authorization rule on the resource, keyed by rule
// name.
func (m *Mock) ListSASRules(_ context.Context, resourceKey string) (map[string]driver.AzureSASRule, error) {
	prefix := sasRuleKey(resourceKey, "")

	out := make(map[string]driver.AzureSASRule)
	for _, k := range m.sasRules.Keys() {
		if !strings.HasPrefix(k, prefix) {
			continue
		}

		rule, ok := m.sasRules.Get(k)
		if !ok {
			continue
		}

		out[strings.TrimPrefix(k, prefix)] = rule
	}

	return out, nil
}

// DeleteSASRule removes a Shared Access authorization rule.
func (m *Mock) DeleteSASRule(ctx context.Context, resourceKey, ruleName string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, containers.ChildID(m.armID(resourceKey), "authorizationRules", ruleName))

	if !m.sasRules.Delete(sasRuleKey(resourceKey, ruleName)) {
		return errors.Newf(errors.NotFound, "authorization rule %q not found", ruleName)
	}

	return nil
}

// RegenerateSASKey rotates a rule's primary or secondary key to a fresh random
// value and persists it, so subsequent GetSASRule / ListKeys reflect the change.
func (m *Mock) RegenerateSASKey(
	_ context.Context, resourceKey, ruleName, policyKey string,
) (driver.AzureSASRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := sasRuleKey(resourceKey, ruleName)

	rule, ok := m.sasRules.Get(key)
	if !ok {
		return driver.AzureSASRule{}, errors.Newf(errors.NotFound, "authorization rule %q not found", ruleName)
	}

	fresh, err := randomKey()
	if err != nil {
		return driver.AzureSASRule{}, err
	}

	switch policyKey {
	case "PrimaryKey", "":
		rule.PrimaryKey = fresh
	case "SecondaryKey":
		rule.SecondaryKey = fresh
	default:
		return driver.AzureSASRule{}, errors.Newf(errors.InvalidArgument,
			"policyKey must be PrimaryKey or SecondaryKey, got %q", policyKey)
	}

	m.sasRules.Set(key, rule)

	return rule, nil
}

// randomKey returns a fresh base64-encoded 256-bit Shared Access key.
func randomKey() (string, error) {
	buf := make([]byte, sasKeyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.Newf(errors.Internal, "generate key: %v", err)
	}

	return base64.StdEncoding.EncodeToString(buf), nil
}

// --- PNS credentials ---

// SetPnsCredentials stores a hub's raw PNS credential properties JSON.
func (m *Mock) SetPnsCredentials(_ context.Context, hubKey, credentialsJSON string) error {
	m.pnsCreds.Set(topicKey(hubKey), credentialsJSON)

	return nil
}

// GetPnsCredentials returns a hub's stored PNS credential properties JSON, or
// the empty string when none were set.
func (m *Mock) GetPnsCredentials(_ context.Context, hubKey string) (string, error) {
	creds, ok := m.pnsCreds.Get(topicKey(hubKey))
	if !ok {
		return "", nil
	}

	return creds, nil
}

// --- data-plane device registrations ---

// defaultPlatform is the kind of a registration that names none.
const defaultPlatform = "GcmRegistrationDescription"

// CreateRegistration stores a new device registration under the hub, assigning
// a registration id and ETag and stamping the write time.
func (m *Mock) CreateRegistration(
	_ context.Context, hubKey string, reg driver.AzureRegistration,
) (driver.AzureRegistration, error) {
	if reg.RegistrationID == "" {
		reg.RegistrationID = idgen.GenerateID("")
	}

	reg.Platform = cmp.Or(reg.Platform, defaultPlatform)
	reg.ETag = "1"
	reg.Updated = m.opts.Clock.Now().UTC()
	m.registrations.Set(regKey(hubKey, reg.RegistrationID), reg)

	return reg, nil
}

// GetRegistration returns a device registration by id.
func (m *Mock) GetRegistration(
	_ context.Context, hubKey, registrationID string,
) (driver.AzureRegistration, error) {
	reg, ok := m.registrations.Get(regKey(hubKey, registrationID))
	if !ok {
		return driver.AzureRegistration{}, errors.Newf(errors.NotFound, "registration %q not found", registrationID)
	}

	return reg, nil
}

// ListRegistrations returns every registration under the hub.
func (m *Mock) ListRegistrations(_ context.Context, hubKey string) ([]driver.AzureRegistration, error) {
	prefix := regKey(hubKey, "")

	var out []driver.AzureRegistration

	for _, k := range m.registrations.Keys() {
		if !strings.HasPrefix(k, prefix) {
			continue
		}

		if reg, ok := m.registrations.Get(k); ok {
			out = append(out, reg)
		}
	}

	return out, nil
}

// DeleteRegistration removes a device registration.
func (m *Mock) DeleteRegistration(_ context.Context, hubKey, registrationID string) error {
	if !m.registrations.Delete(regKey(hubKey, registrationID)) {
		return errors.Newf(errors.NotFound, "registration %q not found", registrationID)
	}

	return nil
}
