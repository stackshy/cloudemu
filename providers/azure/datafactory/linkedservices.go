package datafactory

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

// Compile-time check that Mock implements LinkedServices.
var _ driver.LinkedServices = (*Mock)(nil)

const (
	linkedServicesType     = "linkedservices"
	linkedServicesFullType = providerNamespace + "/" + factoriesType + "/" + linkedServicesType

	minLinkedServiceNameLen = 1
	maxLinkedServiceNameLen = 260
	invalidLinkedServiceChr = "<>*#.%&:\\+?/"
	secureStringMask        = "**********"
)

func linkedServiceKey(sub, rg, factoryName, name string) string {
	return key(sub, rg, factoryName) + "/" + strings.ToLower(name)
}

func (m *Mock) nextLinkedServiceETagSeq() uint64 {
	var seq uint64

	_ = m.linkedServiceETagSeq.Mutate(func(v *uint64) error {
		*v++
		seq = *v

		return nil
	})

	return seq
}

func nextLinkedServiceETag(k, prevETag string, seq uint64) string {
	return `"` + idgen.SyntheticGUID(fmt.Sprintf("datafactory/linkedservice/etag/%s/%d/%s", k, seq, prevETag)) + `"`
}

func isWeakETag(tag string) bool {
	return strings.HasPrefix(tag, "W/") || strings.HasPrefix(tag, "w/")
}

func stripWeakPrefix(tag string) string {
	if isWeakETag(tag) {
		return tag[2:]
	}

	return tag
}

// splitETagList splits a comma-separated entity-tag header only outside quoted
// strings so commas inside quoted tags (e.g. "a,*,b") stay intact. Per RFC 9110
// §8.8.3, opaque-tag does not treat '\' as an escape character.
func splitETagList(header string) []string {
	var (
		parts    []string
		start    int
		inQuotes bool
	)

	for i := range len(header) {
		ch := header[i]

		if ch == '"' {
			inQuotes = !inQuotes
			continue
		}

		if ch == ',' && !inQuotes {
			if tok := strings.TrimSpace(header[start:i]); tok != "" {
				parts = append(parts, tok)
			}

			start = i + 1
		}
	}

	if tok := strings.TrimSpace(header[start:]); tok != "" {
		parts = append(parts, tok)
	}

	return parts
}

func etagMatchesStrong(stored, header string) bool {
	header = strings.TrimSpace(header)
	if header == "" {
		return true
	}

	for _, cand := range splitETagList(header) {
		if cand == "*" {
			return stored != ""
		}

		if isWeakETag(cand) || isWeakETag(stored) {
			continue
		}

		if stored != "" && cand == stored {
			return true
		}
	}

	return false
}

func etagMatchesWeak(stored, header string) bool {
	header = strings.TrimSpace(header)
	if header == "" || stored == "" {
		return false
	}

	storedOpaque := stripWeakPrefix(stored)

	for _, cand := range splitETagList(header) {
		if cand == "*" {
			return true
		}

		if stripWeakPrefix(cand) == storedOpaque {
			return true
		}
	}

	return false
}

func validateLinkedServiceConfig(cfg *driver.LinkedServiceConfig) error {
	if cfg.ResourceGroup == "" {
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	}

	if cfg.FactoryName == "" {
		return cerrors.New(cerrors.InvalidArgument, "factory name is required")
	}

	if err := validateChildResourceName("linked service", cfg.Name); err != nil {
		return err
	}

	if cfg.Properties == nil {
		return cerrors.New(cerrors.InvalidArgument, "linked service properties are required")
	}

	typ, ok := cfg.Properties["type"].(string)
	if !ok || strings.TrimSpace(typ) == "" {
		return cerrors.New(cerrors.InvalidArgument, "linked service properties.type must be a non-empty string")
	}

	return nil
}

// validateChildResourceName enforces the Azure Data Factory 2018-06-01 name
// pattern ^[A-Za-z0-9_][^<>*#.%&:\\+?/]*$ with length 1..260.
func validateChildResourceName(kind, name string) error {
	n := utf8.RuneCountInString(name)
	if n < minLinkedServiceNameLen || n > maxLinkedServiceNameLen {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s name %q must be between 1 and 260 characters", kind, name)
	}

	first := name[0]
	if !isASCIIAlnum(first) && first != '_' {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s name %q must start with a letter, digit, or underscore", kind, name)
	}

	if strings.ContainsAny(name[1:], invalidLinkedServiceChr) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s name %q contains disallowed characters", kind, name)
	}

	return nil
}

func cloneLinkedService(ls *driver.LinkedService) *driver.LinkedService {
	out := *ls
	out.Properties = cloneAnyMap(ls.Properties)

	return &out
}

func cloneMaskedLinkedService(ls *driver.LinkedService) *driver.LinkedService {
	out := cloneLinkedService(ls)
	maskSecureStrings(out.Properties)

	return out
}

func maskSecureStrings(v any) {
	switch t := v.(type) {
	case map[string]any:
		maskSecureStringAnyMap(t)
	case map[string]string:
		if strings.EqualFold(t["type"], "SecureString") {
			if _, hasVal := t["value"]; hasVal {
				t["value"] = secureStringMask
			}
		}
	case []any:
		for _, elem := range t {
			maskSecureStrings(elem)
		}
	default:
		maskSecureStringsReflect(v)
	}
}

func maskSecureStringsReflect(v any) {
	if v == nil {
		return
	}

	rv := reflect.ValueOf(v)

	switch rv.Kind() { //nolint:exhaustive // only maps and slices can hold nested SecureString values here
	case reflect.Map:
		maskSecureStringReflectMap(rv)
	case reflect.Slice:
		for i := range rv.Len() {
			maskSecureStrings(rv.Index(i).Interface())
		}
	}
}

func maskSecureStringReflectMap(rv reflect.Value) {
	if rv.IsNil() {
		return
	}

	if rv.Type().Key().Kind() == reflect.String {
		maskSecureStringReflectMapEntry(rv)
	}

	iter := rv.MapRange()
	for iter.Next() {
		maskSecureStrings(iter.Value().Interface())
	}
}

func maskSecureStringReflectMapEntry(rv reflect.Value) {
	keyType := rv.Type().Key()

	typVal := rv.MapIndex(reflect.ValueOf("type").Convert(keyType))
	if !typVal.IsValid() {
		return
	}

	typ, ok := typVal.Interface().(string)
	if !ok || !strings.EqualFold(typ, "SecureString") {
		return
	}

	valKey := reflect.ValueOf("value").Convert(keyType)

	val := rv.MapIndex(valKey)
	if !val.IsValid() {
		return
	}

	if _, isStr := val.Interface().(string); !isStr {
		return
	}

	maskVal := reflect.ValueOf(secureStringMask)
	if maskVal.Type().AssignableTo(rv.Type().Elem()) {
		rv.SetMapIndex(valKey, maskVal)
	}
}

func maskSecureStringAnyMap(m map[string]any) {
	if typ, ok := m["type"].(string); ok && strings.EqualFold(typ, "SecureString") {
		if _, hasVal := m["value"].(string); hasVal {
			m["value"] = secureStringMask
		}
	}

	for _, child := range m {
		maskSecureStrings(child)
	}
}

// childOf reports whether a child stored with the first three values belongs to
// the factory the last three name.
func childOf(haveSub, haveGroup, haveFactory, sub, group, factory string) bool {
	return strings.EqualFold(haveSub, sub) && strings.EqualFold(haveGroup, group) && strings.EqualFold(haveFactory, factory)
}

func (m *Mock) requireFactoryLocked(sub, rg, factoryName string) (driver.Factory, error) {
	f, ok := m.factories.Get(key(sub, rg, factoryName))
	if !ok {
		return driver.Factory{}, cerrors.Newf(cerrors.NotFound, "factory %q not found", factoryName)
	}

	return f, nil
}

// CreateOrUpdateLinkedService creates or replaces a linked service under an existing factory.
//
//nolint:gocritic // hugeParam: cfg matches the driver interface signature; copied once on entry.
func (m *Mock) CreateOrUpdateLinkedService(ctx context.Context, cfg driver.LinkedServiceConfig) (*driver.LinkedService, error) {
	if err := validateLinkedServiceConfig(&cfg); err != nil {
		return nil, err
	}

	sub := cfg.Subscription
	if sub == "" {
		sub = m.sub(ctx, cfg.ResourceGroup, cfg.FactoryName)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	factory, err := m.requireFactoryLocked(sub, cfg.ResourceGroup, cfg.FactoryName)
	if err != nil {
		return nil, err
	}

	k := linkedServiceKey(sub, cfg.ResourceGroup, cfg.FactoryName, cfg.Name)
	existing, existed := m.linkedServices.Get(k)

	if strings.TrimSpace(cfg.IfMatch) != "" {
		if !existed || !etagMatchesStrong(existing.ETag, cfg.IfMatch) {
			return nil, cerrors.Newf(cerrors.Aborted, "if-match etag %s does not match linked service %q", cfg.IfMatch, cfg.Name)
		}
	}

	ls := driver.LinkedService{
		ID:            factory.ID + "/" + linkedServicesType + "/" + cfg.Name,
		Name:          cfg.Name,
		FactoryName:   factory.Name,
		Subscription:  factory.Subscription,
		ResourceGroup: factory.ResourceGroup,
		Properties:    cloneAnyMap(cfg.Properties),
		ETag:          nextLinkedServiceETag(k, existing.ETag, m.nextLinkedServiceETagSeq()),
	}

	m.linkedServices.Set(k, ls)

	return cloneLinkedService(&ls), nil
}

// GetLinkedService returns one linked service and reports whether If-None-Match matched.
func (m *Mock) GetLinkedService(
	ctx context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
) (*driver.LinkedService, bool, error) {
	sub := m.sub(ctx, resourceGroup, factoryName)

	return getChildByName(
		m, m.linkedServices, sub, resourceGroup, factoryName, "linked service", name,
		linkedServiceKey(sub, resourceGroup, factoryName, name), ifNoneMatch,
		cloneMaskedLinkedService, func(ls *driver.LinkedService) string { return ls.ETag },
	)
}

// DeleteLinkedService removes a linked service and reports whether it existed.
func (m *Mock) DeleteLinkedService(ctx context.Context, resourceGroup, factoryName, name string) (existed bool, err error) {
	sub := m.sub(ctx, resourceGroup, factoryName)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, linkedServicesFullType, factoryName, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err = m.requireFactoryLocked(sub, resourceGroup, factoryName); err != nil {
		return false, err
	}

	k := linkedServiceKey(sub, resourceGroup, factoryName, name)
	if ls, exists := m.linkedServices.Get(k); exists {
		if dsName := m.datasetReferencingLinkedServiceLocked(sub, resourceGroup, factoryName, ls.Name); dsName != "" {
			return false, cerrors.Newf(cerrors.FailedPrecondition,
				"the document cannot be deleted since it is referenced by dataset %q", dsName)
		}

		if by := m.pipelineReferencingLocked(sub, resourceGroup, factoryName, linkedServiceRefType, ls.Name); by != "" {
			return false, referencedByPipelineError(by)
		}

		return m.linkedServices.Delete(k), nil
	}

	return false, nil
}

// ListLinkedServicesByFactory lists the linked services of a factory, ordered by ID.
func (m *Mock) ListLinkedServicesByFactory(ctx context.Context, resourceGroup, factoryName string) ([]driver.LinkedService, error) {
	sub := m.sub(ctx, resourceGroup, factoryName)

	return listChildrenByFactory(
		m, m.linkedServices, sub, resourceGroup, factoryName,
		func(ls *driver.LinkedService) bool {
			return childOf(ls.Subscription, ls.ResourceGroup, ls.FactoryName, sub, resourceGroup, factoryName)
		},
		cloneMaskedLinkedService, func(ls *driver.LinkedService) string { return ls.ID },
	)
}

func getChildByName[T any](
	m *Mock,
	store *memstore.Store[T],
	sub, resourceGroup, factoryName, kind, name, itemKey, ifNoneMatch string,
	cloneMasked func(*T) *T,
	etagOf func(*T) string,
) (out *T, notModified bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err = m.requireFactoryLocked(sub, resourceGroup, factoryName); err != nil {
		return nil, false, err
	}

	item, ok := store.Get(itemKey)
	if !ok {
		return nil, false, cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
	}

	return cloneMasked(&item), etagMatchesWeak(etagOf(&item), ifNoneMatch), nil
}

func listChildrenByFactory[T any](
	m *Mock,
	store *memstore.Store[T],
	sub, resourceGroup, factoryName string,
	match func(*T) bool,
	cloneMasked func(*T) *T,
	idOf func(*T) string,
) ([]T, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.requireFactoryLocked(sub, resourceGroup, factoryName); err != nil {
		return nil, err
	}

	all := store.SortedValues()
	out := make([]T, 0)

	for i := range all {
		if match(&all[i]) {
			out = append(out, *cloneMasked(&all[i]))
		}
	}

	sort.Slice(out, func(i, j int) bool { return idOf(&out[i]) < idOf(&out[j]) })

	return out, nil
}

func (m *Mock) deleteLinkedServicesLocked(sub, resourceGroup, factoryName string) []string {
	var deleted []string

	for _, k := range m.linkedServices.Keys() {
		ls, ok := m.linkedServices.Get(k)
		if !ok {
			continue
		}

		if childOf(ls.Subscription, ls.ResourceGroup, ls.FactoryName, sub, resourceGroup, factoryName) {
			m.linkedServices.Delete(k)

			deleted = append(deleted, ls.Name)
		}
	}

	return deleted
}
