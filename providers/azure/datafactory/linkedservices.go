package datafactory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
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

func linkedServiceKey(rg, factoryName, name string) string {
	return strings.ToLower(rg) + "/" + strings.ToLower(factoryName) + "/" + strings.ToLower(name)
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
// strings so commas inside quoted tags (e.g. "a,*,b") stay intact.
func splitETagList(header string) []string {
	var (
		parts    []string
		start    int
		inQuotes bool
		escaped  bool
	)

	for i := range len(header) {
		ch := header[i]

		if escaped {
			escaped = false
			continue
		}

		if inQuotes && ch == '\\' {
			escaped = true
			continue
		}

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

	if err := validateLinkedServiceName(cfg.Name); err != nil {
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

// validateLinkedServiceName enforces the Azure Data Factory 2018-06-01 name
// pattern ^[A-Za-z0-9_][^<>*#.%&:\\+?/]*$ with length 1..260.
func validateLinkedServiceName(name string) error {
	n := utf8.RuneCountInString(name)
	if n < minLinkedServiceNameLen || n > maxLinkedServiceNameLen {
		return cerrors.Newf(cerrors.InvalidArgument,
			"linked service name %q must be between 1 and 260 characters", name)
	}

	first := name[0]
	if !isASCIIAlnum(first) && first != '_' {
		return cerrors.Newf(cerrors.InvalidArgument,
			"linked service name %q must start with a letter, digit, or underscore", name)
	}

	if strings.ContainsAny(name[1:], invalidLinkedServiceChr) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"linked service name %q contains disallowed characters", name)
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

func (m *Mock) requireFactoryLocked(rg, factoryName string) (driver.Factory, error) {
	f, ok := m.factories.Get(key(rg, factoryName))
	if !ok {
		return driver.Factory{}, cerrors.Newf(cerrors.NotFound, "factory %q not found", factoryName)
	}

	return f, nil
}

// CreateOrUpdateLinkedService creates or replaces a linked service under an existing factory.
//
//nolint:gocritic // hugeParam: cfg matches the driver interface signature; copied once on entry.
func (m *Mock) CreateOrUpdateLinkedService(_ context.Context, cfg driver.LinkedServiceConfig) (*driver.LinkedService, error) {
	if err := validateLinkedServiceConfig(&cfg); err != nil {
		return nil, err
	}

	m.lsMu.Lock()
	defer m.lsMu.Unlock()

	factory, err := m.requireFactoryLocked(cfg.ResourceGroup, cfg.FactoryName)
	if err != nil {
		return nil, err
	}

	k := linkedServiceKey(cfg.ResourceGroup, cfg.FactoryName, cfg.Name)
	existing, existed := m.linkedServices.Get(k)

	if strings.TrimSpace(cfg.IfMatch) != "" {
		if !existed || !etagMatchesStrong(existing.ETag, cfg.IfMatch) {
			return nil, cerrors.Newf(cerrors.Aborted, "if-match etag %s does not match linked service %q", cfg.IfMatch, cfg.Name)
		}
	}

	sub := factory.Subscription
	if sub == "" {
		sub = m.subOrDefault(cfg.Subscription)
	}

	ls := driver.LinkedService{
		ID:            factory.ID + "/" + linkedServicesType + "/" + cfg.Name,
		Name:          cfg.Name,
		FactoryName:   factory.Name,
		Subscription:  sub,
		ResourceGroup: factory.ResourceGroup,
		Properties:    cloneAnyMap(cfg.Properties),
		ETag:          nextLinkedServiceETag(k, existing.ETag, m.nextLinkedServiceETagSeq()),
	}

	m.linkedServices.Set(k, ls)

	return cloneLinkedService(&ls), nil
}

// GetLinkedService returns one linked service and reports whether If-None-Match matched.
func (m *Mock) GetLinkedService(
	_ context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
) (*driver.LinkedService, bool, error) {
	m.lsMu.Lock()
	defer m.lsMu.Unlock()

	if _, err := m.requireFactoryLocked(resourceGroup, factoryName); err != nil {
		return nil, false, err
	}

	ls, ok := m.linkedServices.Get(linkedServiceKey(resourceGroup, factoryName, name))
	if !ok {
		return nil, false, cerrors.Newf(cerrors.NotFound, "linked service %q not found", name)
	}

	return cloneMaskedLinkedService(&ls), etagMatchesWeak(ls.ETag, ifNoneMatch), nil
}

// DeleteLinkedService removes a linked service and reports whether it existed.
func (m *Mock) DeleteLinkedService(ctx context.Context, resourceGroup, factoryName, name string) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, "", resourceGroup, linkedServicesFullType, factoryName, name)

	m.lsMu.Lock()
	defer m.lsMu.Unlock()

	if _, err = m.requireFactoryLocked(resourceGroup, factoryName); err != nil {
		return false, err
	}

	return m.linkedServices.Delete(linkedServiceKey(resourceGroup, factoryName, name)), nil
}

// ListLinkedServicesByFactory lists the linked services of a factory, ordered by ID.
func (m *Mock) ListLinkedServicesByFactory(_ context.Context, resourceGroup, factoryName string) ([]driver.LinkedService, error) {
	m.lsMu.Lock()
	defer m.lsMu.Unlock()

	if _, err := m.requireFactoryLocked(resourceGroup, factoryName); err != nil {
		return nil, err
	}

	all := m.linkedServices.SortedValues()
	out := make([]driver.LinkedService, 0)

	for i := range all {
		if strings.EqualFold(all[i].ResourceGroup, resourceGroup) && strings.EqualFold(all[i].FactoryName, factoryName) {
			out = append(out, *cloneMaskedLinkedService(&all[i]))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

func (m *Mock) deleteLinkedServicesLocked(resourceGroup, factoryName string) []string {
	var deleted []string

	for _, k := range m.linkedServices.Keys() {
		ls, ok := m.linkedServices.Get(k)
		if !ok {
			continue
		}

		if strings.EqualFold(ls.ResourceGroup, resourceGroup) && strings.EqualFold(ls.FactoryName, factoryName) {
			m.linkedServices.Delete(k)

			deleted = append(deleted, ls.Name)
		}
	}

	return deleted
}
