package loganalytics

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// kindTables is the one child kind whose delete succeeds when it is missing:
// the REST reference documents 204 for it and 404 for the others.
const kindTables = "tables"

// PutWorkspaceChild creates or replaces a child of an existing workspace.
func (m *Mock) PutWorkspaceChild(
	ctx context.Context, subscription, resourceGroup, workspace string, child *driver.ChildResource,
) (*driver.ChildResource, error) {
	key, err := m.existingWorkspace(ctx, subscription, resourceGroup, workspace)
	if err != nil {
		return nil, err
	}

	if err := checkChild(child); err != nil {
		return nil, err
	}

	if strings.EqualFold(child.Kind, "savedSearches") && child.Etag != "" && child.Etag != "*" {
		if cur, ok := m.arm.Child(key, child.Kind, child.Name); ok && cur.Etag != "" && cur.Etag != child.Etag {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "etag %q is stale", child.Etag)
		}
	}

	stored := cloneChild(child)
	stored.Workspace = key
	m.arm.SetChild(stored)

	return cloneChild(stored), nil
}

// GetWorkspaceChild returns one child of a workspace, or NotFound.
func (m *Mock) GetWorkspaceChild(
	ctx context.Context, subscription, resourceGroup, workspace, kind, name string,
) (*driver.ChildResource, error) {
	key, err := m.existingWorkspace(ctx, subscription, resourceGroup, workspace)
	if err != nil {
		return nil, err
	}

	c, ok := m.arm.Child(key, kind, name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "%s %s not found", kind, name)
	}

	return cloneChild(c), nil
}

// DeleteWorkspaceChild deletes one child of a workspace, reporting whether it
// existed. Only a missing table is no error.
func (m *Mock) DeleteWorkspaceChild(
	ctx context.Context, subscription, resourceGroup, workspace, kind, name string,
) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.OperationalInsights/workspaces/"+kind, workspace, name)

	key, err := m.existingWorkspace(ctx, subscription, resourceGroup, workspace)
	if err != nil {
		return false, err
	}

	if m.arm.DeleteChild(key, kind, name) {
		return true, nil
	}

	if strings.EqualFold(kind, kindTables) {
		return false, nil
	}

	return false, cerrors.NewReason(cerrors.NotFound, "NotFound", kind+" "+name+" not found")
}

// ListWorkspaceChildren returns a workspace's children of one kind, ordered by
// name.
func (m *Mock) ListWorkspaceChildren(
	ctx context.Context, subscription, resourceGroup, workspace, kind string,
) ([]driver.ChildResource, error) {
	key, err := m.existingWorkspace(ctx, subscription, resourceGroup, workspace)
	if err != nil {
		return nil, err
	}

	items := m.arm.Children(key, kind)
	out := make([]driver.ChildResource, len(items))

	for i, c := range items {
		out[i] = *cloneChild(c)
	}

	return out, nil
}

// existingWorkspace returns the key of a workspace, or NotFound.
func (m *Mock) existingWorkspace(ctx context.Context, subscription, resourceGroup, name string) (string, error) {
	if _, err := m.GetLogGroupScoped(ctx, subscription, resourceGroup, name); err != nil {
		return "", err
	}

	return m.groupKey(scope.Scope{Subscription: subscription, ResourceGroup: resourceGroup}, name), nil
}

// cloneChild returns a copy that shares nothing with c.
func cloneChild(c *driver.ChildResource) *driver.ChildResource {
	out := *c
	out.Properties, _ = memstore.CloneTree(c.Properties).(map[string]any)

	return &out
}

func childKey(workspace, kind, name string) string {
	return workspace + "|" + kind + "|" + name
}

// SetChild stores a workspace child.
func (s *ARMState) SetChild(res *driver.ChildResource) {
	s.children.Set(childKey(res.Workspace, res.Kind, res.Name), res)
}

// Child returns a workspace child.
func (s *ARMState) Child(workspace, kind, name string) (*driver.ChildResource, bool) {
	return s.children.Get(childKey(workspace, kind, name))
}

// DeleteChild removes a workspace child, reporting whether it existed.
func (s *ARMState) DeleteChild(workspace, kind, name string) bool {
	return s.children.Delete(childKey(workspace, kind, name))
}

// Children returns a workspace's children of one kind sorted by name.
func (s *ARMState) Children(workspace, kind string) []*driver.ChildResource {
	prefix := workspace + "|" + kind + "|"

	var out []*driver.ChildResource

	for k, c := range s.children.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, c)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// checkChild refuses child values Azure refuses.
func checkChild(child *driver.ChildResource) error {
	props := child.Properties

	switch {
	case strings.EqualFold(child.Kind, kindTables):
		if v, ok := props["retentionInDays"].(float64); ok && (v < 4 || v > 730) {
			return cerrors.Newf(cerrors.InvalidArgument, "retentionInDays %v is not valid: between 4 and 730", v)
		}

		if v, ok := props["totalRetentionInDays"].(float64); ok && (v < 4 || v > 4383) {
			return cerrors.Newf(cerrors.InvalidArgument, "totalRetentionInDays %v is not valid: between 4 and 4383", v)
		}

		if v, ok := props["plan"].(string); ok && v != "" && v != "Basic" && v != "Analytics" {
			return cerrors.Newf(cerrors.InvalidArgument, "plan %q is not valid", v)
		}
	case strings.EqualFold(child.Kind, "savedSearches"):
		for _, field := range []string{"category", "displayName", "query"} {
			if v, _ := props[field].(string); v == "" {
				return cerrors.Newf(cerrors.InvalidArgument, "%s is required", field)
			}
		}
	case strings.EqualFold(child.Kind, "dataExportRules"):
		if len(props) == 0 {
			return cerrors.New(cerrors.InvalidArgument, "properties are required")
		}
	}

	return nil
}
