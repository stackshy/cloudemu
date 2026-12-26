package driver

import "context"

// SQLControlState says whether the workspace's managed identity may control
// its SQL pools.
type SQLControlState string

// States of the managed identity SQL control setting.
const (
	SQLControlEnabled  SQLControlState = "Enabled"
	SQLControlDisabled SQLControlState = "Disabled"
)

// SQLControls manages the managed identity SQL control setting. Every
// workspace has exactly one, disabled until it is set.
type SQLControls interface {
	// SetSQLControl sets the desired state; any state but enabled or disabled is an InvalidArgument.
	SetSQLControl(ctx context.Context, ws WorkspaceRef, desired SQLControlState) (*SQLControl, error)
	// GetSQLControl returns the setting.
	GetSQLControl(ctx context.Context, ws WorkspaceRef) (*SQLControl, error)
}

// SQLControl is the managed identity SQL control setting of a workspace.
type SQLControl struct {
	ID           string
	DesiredState SQLControlState
	ActualState  SQLControlState
}
