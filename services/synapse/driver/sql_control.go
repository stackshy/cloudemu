package driver

import "context"

// SettingState turns a setting on or off.
type SettingState string

// States of a setting.
const (
	SettingEnabled  SettingState = "Enabled"
	SettingDisabled SettingState = "Disabled"
)

// SQLControls manages the managed identity SQL control setting: whether the
// identity of a workspace may control its SQL pools. Every workspace has the
// setting, disabled until it is set.
type SQLControls interface {
	// SetSQLControl sets the desired state.
	SetSQLControl(ctx context.Context, ws WorkspaceRef, desired SettingState) (*SQLControl, error)
	// GetSQLControl returns the setting.
	GetSQLControl(ctx context.Context, ws WorkspaceRef) (*SQLControl, error)
}

// SQLControl is the managed identity SQL control setting of a workspace.
type SQLControl struct {
	ID           string
	DesiredState SettingState
	ActualState  SettingState
}
