// Package predefinedtags holds the predefined tag names and values of an Azure
// subscription (Tags - Create Or Update / Create Or Update Value / Delete /
// Delete Value, PUT and DELETE /subscriptions/{s}/tagNames/{name}[/tagValues/{value}]),
// with the rules ARM applies to them. The store is part of snapshots so
// serve --persist keeps the names across a restart.
package predefinedtags

import (
	"context"
	"sort"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/predefinedtags/driver"
)

const (
	maxNameLen  = 512
	maxValueLen = 256
)

// reservedPrefixes are the tag-name prefixes ARM keeps for its own use.
func reservedPrefixes() []string { return []string{"microsoft", "azure", "windows"} }

var _ driver.PredefinedTags = (*Mock)(nil)

// Mock is the predefined-tag store keyed by subscription and lower-cased tag
// name (tag names are case-insensitive).
type Mock struct {
	mu    sync.Mutex
	store *memstore.Store[driver.Name]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty store.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[driver.Name](counted)}
}

func key(sub, name string) string {
	return strings.ToLower(sub) + "\x00" + strings.ToLower(name)
}

// ValidateName checks a tag name: 1 to 512 characters, not starting with a
// reserved prefix (microsoft, azure, windows).
func ValidateName(name string) error {
	if name == "" || len(name) > maxNameLen {
		return cerrors.Newf(cerrors.InvalidArgument, "The tag name '%s' is invalid. A tag name can have a maximum of %d characters.",
			name, maxNameLen)
	}

	if strings.ContainsAny(name, "<>%&\\?/") {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The tag name '%s' is invalid. A tag name cannot contain <, >, %%, &, \\, ? or /.", name)
	}

	lower := strings.ToLower(name)
	for _, p := range reservedPrefixes() {
		if strings.HasPrefix(lower, p) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"The tag name '%s' is invalid. Tag names cannot have the following prefixes which are reserved for Azure use: "+
					"'microsoft', 'azure', 'windows'.", name)
		}
	}

	return nil
}

// CreateOrUpdateTagName predefines a tag name. It reports whether the name is
// new; an existing name is returned unchanged.
func (m *Mock) CreateOrUpdateTagName(_ context.Context, sub, name string) (tag *driver.Name, created bool, err error) {
	if err := ValidateName(name); err != nil {
		return nil, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if n, ok := m.store.Get(key(sub, name)); ok {
		return copyOf(n), false, nil
	}

	n := driver.Name{Subscription: sub, Name: name}
	m.store.Set(key(sub, name), n)

	return copyOf(n), true, nil
}

// CreateOrUpdateTagValue predefines a value under a tag name, predefining the
// name too when needed. It reports whether the value is new.
func (m *Mock) CreateOrUpdateTagValue(_ context.Context, sub, name, value string) (tag *driver.Name, created bool, err error) {
	if err := ValidateName(name); err != nil {
		return nil, false, err
	}

	if len(value) > maxValueLen {
		return nil, false, cerrors.Newf(cerrors.InvalidArgument,
			"The tag value '%s' is invalid. A tag value can have a maximum of %d characters.", value, maxValueLen)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.store.Get(key(sub, name))
	if !ok {
		n = driver.Name{Subscription: sub, Name: name}
	}

	for _, v := range n.Values {
		if v == value {
			return copyOf(n), false, nil
		}
	}

	values := append(append([]string(nil), n.Values...), value)
	sort.Strings(values)

	n.Values = values
	m.store.Set(key(sub, name), n)

	return copyOf(n), true, nil
}

// DeleteTagName removes a predefined tag name. inUse reports whether any
// resource or resource group carries the name; ARM refuses to delete a name in
// use or one that still has predefined values. It reports whether the name
// existed.
func (m *Mock) DeleteTagName(_ context.Context, sub, name string, inUse bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.store.Get(key(sub, name))
	if !ok {
		return false, nil
	}

	if inUse {
		return false, cerrors.Newf(cerrors.FailedPrecondition,
			"The tag name '%s' cannot be deleted because it is in use as a tag name for a resource.", n.Name)
	}

	if len(n.Values) > 0 {
		return false, cerrors.Newf(cerrors.FailedPrecondition,
			"The tag name '%s' cannot be deleted because it still has predefined values. Delete the values first.", n.Name)
	}

	m.store.Delete(key(sub, name))

	return true, nil
}

// DeleteTagValue removes a predefined value. inUse reports whether a resource
// carries the name with this value; ARM refuses to delete it then. It
// reports whether the value existed.
func (m *Mock) DeleteTagValue(_ context.Context, sub, name, value string, inUse bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.store.Get(key(sub, name))
	if !ok {
		return false, nil
	}

	kept := make([]string, 0, len(n.Values))

	for _, v := range n.Values {
		if v != value {
			kept = append(kept, v)
		}
	}

	if len(kept) == len(n.Values) {
		return false, nil
	}

	if inUse {
		return false, cerrors.Newf(cerrors.FailedPrecondition,
			"The tag value '%s' cannot be deleted because it is in use as a value of tag '%s' for a resource.", value, n.Name)
	}

	n.Values = kept
	m.store.Set(key(sub, name), n)

	return true, nil
}

// ListTagNames returns the predefined names of a subscription.
func (m *Mock) ListTagNames(_ context.Context, sub string) ([]driver.Name, error) {
	prefix := strings.ToLower(sub) + "\x00"

	var out []driver.Name

	for k, n := range m.store.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, n.Clone())
		}
	}

	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })

	return out, nil
}

func copyOf(n driver.Name) *driver.Name {
	n = n.Clone()

	return &n
}
