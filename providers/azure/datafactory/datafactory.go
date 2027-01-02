// Package datafactory provides an in-memory implementation of the Azure Data
// Factory (Microsoft.DataFactory/factories) control plane. The ARM body is
// stored natively (its shape has no cross-cloud equivalent), keyed by
// (resourceGroup, name).
//
// A system-assigned identity's principalId/tenantId are synthesized once and are
// stable per resource; createTime is stamped once at first create and preserved
// across later updates. Both are the prime Terraform drift suspects, so neither
// is ever regenerated on read.
package datafactory

import (
	"context"
	"fmt"
	"hash/fnv"
	"reflect"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// Compile-time check that Mock implements the Data Factory store.
var _ driver.Factories = (*Mock)(nil)

const (
	providerNamespace = "Microsoft.DataFactory"
	factoriesType     = "factories"

	minFactoryNameLen = 3
	maxFactoryNameLen = 63

	// emulatorTenantID is the single Azure AD directory (tenant) that all
	// system-assigned identities in this emulator belong to. Real Azure has one
	// tenant per directory, so this is a fixed emulator-wide value rather than a
	// per-resource synthesized GUID.
	emulatorTenantID = "11111111-1111-1111-1111-111111111111"
)

// Mock is an in-memory Data Factory store.
type Mock struct {
	containers.Reporter

	mu                   sync.Mutex
	etagSeq              *memstore.Cell[uint64]
	factories            *memstore.Store[driver.Factory]
	linkedServices       *memstore.Store[driver.LinkedService]
	linkedServiceETagSeq *memstore.Cell[uint64]
	datasets             *memstore.Store[driver.Dataset]
	datasetETagSeq       *memstore.Cell[uint64]
	pipelines            *memstore.Store[driver.Pipeline]
	pipelineETagSeq      *memstore.Cell[uint64]
	opts                 *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Data Factory mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:               writes,
		etagSeq:              memstore.NewCell[uint64](0, counted),
		factories:            memstore.New[driver.Factory](counted),
		linkedServices:       memstore.New[driver.LinkedService](counted),
		linkedServiceETagSeq: memstore.NewCell[uint64](0, counted),
		datasets:             memstore.New[driver.Dataset](counted),
		datasetETagSeq:       memstore.NewCell[uint64](0, counted),
		pipelines:            memstore.New[driver.Pipeline](counted),
		pipelineETagSeq:      memstore.NewCell[uint64](0, counted),
		opts:                 opts,
	}
}

func (m *Mock) nextETagSeq() uint64 {
	var seq uint64

	_ = m.etagSeq.Mutate(func(v *uint64) error {
		*v++
		seq = *v

		return nil
	})

	return seq
}

// key keys the store by (subscription, resourceGroup, name). ARM names are
// case-insensitive, so the key is lower-cased; the stored body preserves the
// original casing.
func key(sub, rg, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// sub is the subscription of the call about (rg, name), see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, name string) string {
	return scope.SubscriptionHolding(ctx, m.factories, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// nextFactoryETag derives a quoted ETag that changes on every write (including
// delete-and-recreate under an unchanged clock) while remaining deterministic
// across snapshot restores.
func nextFactoryETag(k, createTime, prevETag string, seq uint64) string {
	return `"` + idgen.SyntheticGUID(fmt.Sprintf("datafactory/etag/%s/%s/%d/%s", k, createTime, seq, prevETag)) + `"`
}

func etagMatches(stored, given string) bool {
	given = strings.TrimSpace(given)
	if strings.HasPrefix(given, "W/") || strings.HasPrefix(given, "w/") {
		return false
	}

	return strings.Trim(strings.TrimSpace(stored), `"`) == strings.Trim(given, `"`)
}

func checkFactoryIfMatch(existed bool, existingETag, ifMatch, name string) error {
	if ifMatch == "" {
		return nil
	}

	if !existed {
		return cerrors.Newf(cerrors.Aborted, "if-match precondition failed: factory %q does not exist", name)
	}

	if strings.TrimSpace(ifMatch) != "*" && !etagMatches(existingETag, ifMatch) {
		return cerrors.Newf(cerrors.Aborted, "if-match etag %s does not match factory %q", ifMatch, name)
	}

	return nil
}

// CreateOrUpdateFactory stores a factory as a full replace and reports whether it
// did not previously exist. On update the computed identity fields (createTime,
// version, provisioningState, id) are preserved so they stay stable across reads.
//
//nolint:gocritic // hugeParam: cfg matches the driver interface signature; copied once on entry.
func (m *Mock) CreateOrUpdateFactory(ctx context.Context, cfg driver.FactoryConfig) (*driver.Factory, bool, error) {
	if err := validateFactoryConfig(&cfg); err != nil {
		return nil, false, err
	}

	sub := cfg.Subscription
	if sub == "" {
		sub = m.sub(ctx, cfg.ResourceGroup, cfg.Name)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, cfg.ResourceGroup, cfg.Name)

	existing, existed := m.factories.Get(k)
	if err := checkFactoryIfMatch(existed, existing.ETag, cfg.IfMatch, cfg.Name); err != nil {
		return nil, false, err
	}

	if existed && cfg.Location != "" &&
		subsdriver.NormalizeLocation(existing.Location) != subsdriver.NormalizeLocation(cfg.Location) {
		return nil, false, cerrors.Newf(
			cerrors.FailedPrecondition,
			"cannot change location of existing factory %q from %q to %q",
			cfg.Name, existing.Location, cfg.Location,
		)
	}

	location := cfg.Location
	if existed && location == "" {
		location = existing.Location
	}

	f := driver.Factory{
		Name:                cfg.Name,
		ResourceGroup:       cfg.ResourceGroup,
		Location:            location,
		Tags:                copyStringMap(cfg.Tags),
		Identity:            resolveIdentity(cfg.Identity, sub, cfg.ResourceGroup, cfg.Name),
		ProvisioningState:   driver.StateSucceeded,
		Version:             driver.Version,
		PublicNetworkAccess: defaultPublicNetworkAccess(cfg.PublicNetworkAccess),
		GlobalParameters:    copyGlobalParameters(cfg.GlobalParameters),
		OtherProps:          cloneAnyMap(cfg.OtherProps),
	}

	if existed {
		// Preserve the resource identity and the computed, immutable-on-update
		// fields so createTime (the prime drift suspect) and the ARM id stay
		// stable across the resource's lifetime.
		f.ID = existing.ID
		f.Subscription = existing.Subscription
		f.CreateTime = existing.CreateTime
	} else {
		f.Subscription = sub
		f.ID = idgen.AzureID(sub, cfg.ResourceGroup, providerNamespace, factoriesType, cfg.Name)
		f.CreateTime = m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05.0000000Z07:00")
	}

	f.ETag = nextFactoryETag(k, f.CreateTime, existing.ETag, m.nextETagSeq())
	m.factories.Set(k, f)

	return cloneFactory(f), !existed, nil
}

// GetFactory returns a factory by resource group and name.
func (m *Mock) GetFactory(ctx context.Context, resourceGroup, name string) (*driver.Factory, error) {
	f, ok := m.factories.Get(key(m.sub(ctx, resourceGroup, name), resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "factory %q not found", name)
	}

	return cloneFactory(f), nil
}

// UpdateFactory applies a PATCH (Factories_Update): tags and identity are
// REPLACED wholesale (resource-level UpdateTags = replace, not merge). A nil
// tags/identity leaves that field unchanged.
func (m *Mock) UpdateFactory(
	ctx context.Context, resourceGroup, name string, tags map[string]string, identity *driver.ManagedIdentity,
) (*driver.Factory, error) {
	return m.PatchFactory(ctx, resourceGroup, name, driver.FactoryUpdate{
		Tags:     tags,
		Identity: identity,
	})
}

func validatePatchUpdate(upd *driver.FactoryUpdate) error {
	if upd.Identity != nil {
		if err := validateIdentity(upd.Identity); err != nil {
			return err
		}
	}

	if upd.PublicNetworkAccess != nil {
		if *upd.PublicNetworkAccess == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid publicNetworkAccess %q: must be Enabled or Disabled", "")
		}

		if err := validatePublicNetworkAccess(*upd.PublicNetworkAccess); err != nil {
			return err
		}
	}

	return nil
}

// PatchFactory applies a partial update to an existing factory, validating
// identity and publicNetworkAccess and enforcing an optional If-Match ETag.
func (m *Mock) PatchFactory(ctx context.Context, resourceGroup, name string, upd driver.FactoryUpdate) (*driver.Factory, error) {
	if err := validatePatchUpdate(&upd); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	sub := m.sub(ctx, resourceGroup, name)
	k := key(sub, resourceGroup, name)

	f, ok := m.factories.Get(k)
	if err := checkFactoryIfMatch(ok, f.ETag, upd.IfMatch, name); err != nil {
		return nil, err
	}

	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "factory %q not found", name)
	}

	if upd.Tags != nil {
		f.Tags = copyStringMap(upd.Tags)
	}

	if upd.Identity != nil {
		f.Identity = resolveIdentity(upd.Identity, sub, resourceGroup, name)
	}

	if upd.PublicNetworkAccess != nil {
		f.PublicNetworkAccess = *upd.PublicNetworkAccess
	}

	f.ETag = nextFactoryETag(k, f.CreateTime, f.ETag, m.nextETagSeq())
	m.factories.Set(k, f)

	return cloneFactory(f), nil
}

// DeleteFactory deletes a factory and cascades to its child pipelines, datasets and
// linked services.
func (m *Mock) DeleteFactory(ctx context.Context, resourceGroup, name string) (err error) {
	sub := m.sub(ctx, resourceGroup, name)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.DataFactory/factories", name)
	k := key(sub, resourceGroup, name)

	m.mu.Lock()

	factory, existed := m.factories.Get(k)
	if !existed {
		m.mu.Unlock()

		return cerrors.Newf(cerrors.NotFound, "factory %q not found", name)
	}

	m.factories.Delete(k)
	cascadedPL := m.deletePipelinesLocked(sub, resourceGroup, name)
	cascadedDS := m.deleteDatasetsLocked(sub, resourceGroup, name)
	cascadedLS := m.deleteLinkedServicesLocked(sub, resourceGroup, name)

	m.mu.Unlock()

	var nilErr error
	for _, plName := range cascadedPL {
		m.Extensions().Deleted(ctx, &nilErr, factory.Subscription, factory.ResourceGroup,
			pipelinesFullType, factory.Name, plName)
	}

	for _, dsName := range cascadedDS {
		m.Extensions().Deleted(ctx, &nilErr, factory.Subscription, factory.ResourceGroup,
			datasetsFullType, factory.Name, dsName)
	}

	for _, lsName := range cascadedLS {
		m.Extensions().Deleted(ctx, &nilErr, factory.Subscription, factory.ResourceGroup,
			linkedServicesFullType, factory.Name, lsName)
	}

	return nil
}

// ListFactoriesByResourceGroup lists factories in a resource group, ordered by ID.
func (m *Mock) ListFactoriesByResourceGroup(ctx context.Context, resourceGroup string) ([]driver.Factory, error) {
	all := m.factories.SortedValues()
	out := make([]driver.Factory, 0, len(all))

	for i := range all {
		if strings.EqualFold(all[i].ResourceGroup, resourceGroup) && scope.Lists(ctx, all[i].Subscription) {
			out = append(out, *cloneFactory(all[i]))
		}
	}

	return out, nil
}

// ListFactories lists every factory in the subscription, ordered by ID.
func (m *Mock) ListFactories(ctx context.Context) ([]driver.Factory, error) {
	all := m.factories.SortedValues()
	out := make([]driver.Factory, 0, len(all))

	for i := range all {
		if scope.Lists(ctx, all[i].Subscription) {
			out = append(out, *cloneFactory(all[i]))
		}
	}

	return out, nil
}

// defaultPublicNetworkAccess applies the Azure default (Enabled) when a request
// omits publicNetworkAccess.
func defaultPublicNetworkAccess(v string) string {
	if v == "" {
		return driver.PublicNetworkAccessEnabled
	}

	return v
}

func validateFactoryConfig(cfg *driver.FactoryConfig) error {
	if cfg.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "factory name is required")
	}

	if cfg.ResourceGroup == "" {
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	}

	if err := validateFactoryName(cfg.Name); err != nil {
		return err
	}

	if err := validatePublicNetworkAccess(cfg.PublicNetworkAccess); err != nil {
		return err
	}

	return validateIdentity(cfg.Identity)
}

func validateFactoryName(name string) error {
	if len(name) < minFactoryNameLen || len(name) > maxFactoryNameLen {
		return cerrors.Newf(cerrors.InvalidArgument, "factory name %q must be between 3 and 63 characters", name)
	}

	if strings.Contains(name, "--") {
		return cerrors.Newf(cerrors.InvalidArgument, "factory name %q must not contain consecutive hyphens", name)
	}

	if !isASCIIAlnum(name[0]) || !isASCIIAlnum(name[len(name)-1]) {
		return cerrors.Newf(cerrors.InvalidArgument, "factory name %q must start and end with a letter or digit", name)
	}

	for i := range len(name) {
		c := name[i]
		if !isASCIIAlnum(c) && c != '-' {
			return cerrors.Newf(cerrors.InvalidArgument, "factory name %q may contain only letters, digits and hyphens", name)
		}
	}

	return nil
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func validatePublicNetworkAccess(v string) error {
	if v == "" {
		return nil
	}

	if strings.EqualFold(v, driver.PublicNetworkAccessEnabled) || strings.EqualFold(v, driver.PublicNetworkAccessDisabled) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "invalid publicNetworkAccess %q: must be Enabled or Disabled", v)
}

func validateIdentity(in *driver.ManagedIdentity) error {
	if in == nil || in.Type == "" {
		return nil
	}

	switch strings.ToLower(strings.ReplaceAll(in.Type, " ", "")) {
	case "none", "systemassigned", "userassigned", "systemassigned,userassigned":
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "invalid identity type %q", in.Type)
	}
}

// resolveIdentity normalizes an incoming managed identity: for a system-assigned
// identity it synthesizes deterministic principal/tenant GUIDs (as Azure does on
// assignment); a nil or "None" identity resolves to nil.
func resolveIdentity(in *driver.ManagedIdentity, sub, resourceGroup, name string) *driver.ManagedIdentity {
	if in == nil || in.Type == "" || strings.EqualFold(in.Type, "None") {
		return nil
	}

	out := &driver.ManagedIdentity{
		Type:         in.Type,
		UserAssigned: append([]string(nil), in.UserAssigned...),
	}

	if strings.Contains(strings.ToLower(in.Type), "systemassigned") {
		// PrincipalID is per-resource: keying on (subscription, resource group,
		// name) keeps it stable across gets/restarts for the same factory while
		// distinguishing same-named factories elsewhere.
		out.PrincipalID = synthGUID("principal/" + strings.ToLower(sub) + "/" + resourceGroup + "/" + name)
		// TenantID is the emulator's single directory (one tenant per directory).
		out.TenantID = emulatorTenantID
	}

	return out
}

// cloneFactory deep-copies a factory so stored and returned values never alias a
// caller's maps or slices.
//
//nolint:gocritic // hugeParam: clone by value is the intent.
func cloneFactory(f driver.Factory) *driver.Factory {
	out := f
	out.Tags = copyStringMap(f.Tags)
	out.GlobalParameters = copyGlobalParameters(f.GlobalParameters)
	out.OtherProps = cloneAnyMap(f.OtherProps)

	if f.Identity != nil {
		id := *f.Identity
		id.UserAssigned = append([]string(nil), f.Identity.UserAssigned...)
		out.Identity = &id
	}

	return &out
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func copyGlobalParameters(in map[string]driver.GlobalParameterSpec) map[string]driver.GlobalParameterSpec {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]driver.GlobalParameterSpec, len(in))
	for k, v := range in {
		out[k] = driver.GlobalParameterSpec{Type: v.Type, Value: cloneAnyValue(v.Value)}
	}

	return out
}

// cloneAnyMap deep-copies a generic JSON map so no request-owned map or slice is
// aliased into the store.
func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}

	return out
}

// cloneAnyValue recursively deep-copies a decoded JSON value or typed Go map/slice.
func cloneAnyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneAnyMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneAnyValue(t[i])
		}

		return out
	default:
		return cloneReflectValue(v)
	}
}

func cloneReflectValue(v any) any {
	if v == nil {
		return nil
	}

	rv := reflect.ValueOf(v)

	switch rv.Kind() { //nolint:exhaustive // only maps and slices can alias mutable heap storage here
	case reflect.Map:
		if rv.IsNil() {
			return v
		}

		out := reflect.MakeMapWithSize(rv.Type(), rv.Len())
		iter := rv.MapRange()

		for iter.Next() {
			setClonedMapEntry(out, iter.Key(), iter.Value(), rv.Type().Elem())
		}

		return out.Interface()
	case reflect.Slice:
		if rv.IsNil() {
			return v
		}

		out := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
		for i := range rv.Len() {
			setClonedSliceElem(out, i, rv.Index(i), rv.Type().Elem())
		}

		return out.Interface()
	default:
		return v
	}
}

func setClonedMapEntry(dst, key, val reflect.Value, elemType reflect.Type) {
	cloned := cloneAnyValue(val.Interface())
	if cloned == nil {
		dst.SetMapIndex(key, reflect.Zero(elemType))
		return
	}

	cv := reflect.ValueOf(cloned)
	if cv.Type().AssignableTo(elemType) {
		dst.SetMapIndex(key, cv)
		return
	}

	dst.SetMapIndex(key, val)
}

func setClonedSliceElem(dst reflect.Value, idx int, val reflect.Value, elemType reflect.Type) {
	cloned := cloneAnyValue(val.Interface())
	if cloned == nil {
		dst.Index(idx).Set(reflect.Zero(elemType))
		return
	}

	cv := reflect.ValueOf(cloned)
	if cv.Type().AssignableTo(elemType) {
		dst.Index(idx).Set(cv)
		return
	}

	dst.Index(idx).Set(val)
}

// guidNodeMask isolates the low 48 bits used as a GUID's final node segment.
const guidNodeMask = 0xffffffffffff

// synthGUID derives a deterministic GUID-shaped string from s, used for
// synthesized identity principal/tenant IDs.
func synthGUID(s string) string {
	h1 := fnv.New64a()
	_, _ = h1.Write([]byte(s))
	a := h1.Sum64()

	h2 := fnv.New64a()
	_, _ = h2.Write([]byte(s + "#salt"))
	b := h2.Sum64()

	// Deliberate truncation + bit-shifting to assemble a GUID-shaped string from
	// hash bits; the value is synthetic, not a real security identifier, and the
	// shift widths are the fixed GUID field boundaries.
	//nolint:gosec,mnd // intentional narrowing + GUID field-width shifts
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		uint32(a>>32), uint16(a>>16), uint16(a), uint16(b>>48), b&guidNodeMask)
}
