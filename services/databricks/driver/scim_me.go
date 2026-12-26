package driver

import "context"

// CurrentUsers says who the caller of a workspace is.
// It is an optional capability of a DataPlane, found by type assertion.
type CurrentUsers interface {
	// CurrentUser returns the caller as a user of the workspace at a host.
	// The caller comes from WithCaller; without one it is a workspace admin.
	// workspaceHost is the host the request was sent to, port allowed. An
	// adb-<id>.<n>.azuredatabricks.net host no workspace has is NotFound. Any
	// other host, such as 127.0.0.1, is the default workspace.
	CurrentUser(ctx context.Context, workspaceHost string) (*CurrentUserInfo, error)
}

// CurrentUserInfo is a SCIM User and the workspace it was asked for in.
type CurrentUserInfo struct {
	ID           string
	UserName     string
	DisplayName  string
	Email        string // empty for a caller known only by its object or application id
	Groups       []UserGroup
	Entitlements []string
	Active       bool
	// WorkspaceID is the numeric id of the workspace, as in its URL. Databricks
	// sends it as the X-Databricks-Org-Id response header.
	WorkspaceID int64
}

// UserGroup is a group a user is a direct member of.
type UserGroup struct {
	ID          string
	DisplayName string
}

// Caller is the authenticated Microsoft Entra identity of a request.
type Caller struct {
	ObjectID string
	AppID    string
}

type callerKey struct{}

// WithCaller returns a copy of ctx carrying the caller.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom returns the caller on ctx. ok is false when the request was not
// authenticated.
func CallerFrom(ctx context.Context) (c Caller, ok bool) {
	c, ok = ctx.Value(callerKey{}).(Caller)

	return c, ok
}
