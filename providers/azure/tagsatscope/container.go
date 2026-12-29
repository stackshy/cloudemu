package tagsatscope

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns a scope at the resource group in or below it that has tags, or
// "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	keys := m.store.Keys()
	slices.Sort(keys)

	for _, k := range keys {
		if scope.IDInResourceGroup(k, in.Subscription, in.ResourceGroup) {
			return k, nil
		}
	}

	return "", nil
}
