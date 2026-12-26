package loganalytics

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a workspace in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.groups, in, "Microsoft.OperationalInsights", "workspaces", func(v *logGroup) (scope.Scope, string) {
		return v.info.Scope, v.info.Name
	}), nil
}

// Purge deletes every workspace in the resource group in, with its metadata and
// child resources. A log group without a scope, such as the sink of the
// function logs, stays.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	return containers.DeleteEach(m.groups.SortedValues(), func(v **logGroup) error {
		at, name := (*v).info.Scope, (*v).info.Name
		if !at.InResourceGroup(in.Subscription, in.ResourceGroup) {
			return nil
		}

		m.arm.DeleteWorkspace(strings.ToLower(at.Subscription) + "/" + strings.ToLower(at.ResourceGroup) + "/" + name)

		return m.DeleteLogGroupScoped(ctx, at.Subscription, at.ResourceGroup, name)
	})
}

// workspaceID is the ARM id of the workspace name, or "".
func (m *Mock) workspaceID(name string) string {
	if _, g, ok := m.find(name); ok {
		return g.info.ResourceID
	}

	return ""
}
