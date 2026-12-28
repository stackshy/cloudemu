package resourcegroups

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Validator = (*Mock)(nil)

// ValidateRestored reports the resources whose resource group does not exist.
//
//cloudemu:nointercept restore validation
func (m *Mock) ValidateRestored(ctx context.Context) error {
	r := m.registry()
	if r == nil {
		return nil
	}

	return r.Validate(ctx)
}

// Named reports whether any subscription has a resource group called name.
func (m *Mock) Named(name string) bool {
	suffix := "/" + strings.ToLower(name)

	return m.store.Any(func(k string, _ map[string]any) bool { return strings.HasSuffix(k, suffix) })
}
