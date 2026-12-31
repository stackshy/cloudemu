package driver

import "context"

// BusPermissions is an OPTIONAL capability, discovered by type assertion: the
// statements in the resource policy of an AWS EventBridge bus.
type BusPermissions interface {
	PutPermission(ctx context.Context, busName string, in PermissionInput) error
	RemovePermission(ctx context.Context, busName, statementID string, removeAll bool) error
}
