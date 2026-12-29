package iam

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a role assignment at the resource group in or below
// it, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	held := ""

	for id, a := range m.roleAssignments {
		if scope.IDInResourceGroup(a.Scope, in.Subscription, in.ResourceGroup) && (held == "" || id < held) {
			held = id
		}
	}

	return held, nil
}
