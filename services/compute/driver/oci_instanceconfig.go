package driver

import "context"

// OCIInstanceConfigurations are saved launch requests.
type OCIInstanceConfigurations interface {
	GetInstanceConfiguration(ctx context.Context, id string) (*OCIInstanceConfiguration, error)
	ListInstanceConfigurations(ctx context.Context, compartmentID string) ([]OCIInstanceConfiguration, error)
	UpdateInstanceConfiguration(ctx context.Context, id string, upd OCIUpdate) (*OCIInstanceConfiguration, error)
	DeleteInstanceConfiguration(ctx context.Context, id string) error
	LaunchFromInstanceConfiguration(ctx context.Context, id string, overrides *OCILaunchSpec) (*Instance, error)
}
