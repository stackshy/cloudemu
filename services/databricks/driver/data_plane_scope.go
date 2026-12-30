package driver

import "context"

// WorkspaceResolver finds the workspace a data-plane request belongs to.
// It is an optional capability of a DataPlane, found by type assertion.
type WorkspaceResolver interface {
	// ResolveWorkspace returns the workspace id the DataPlane methods take.
	// ref is the host of a workspace (adb-<id>.<n>.azuredatabricks.net, without
	// a port) or its ARM id, both compared without case. The empty ref is the
	// default workspace. A ref no workspace has is NotFound.
	ResolveWorkspace(ctx context.Context, ref string) (workspaceID string, err error)
}
