package driver

import "context"

// OCIInstancePools are groups of instances made from one configuration.
type OCIInstancePools interface {
	CreateInstancePool(
		ctx context.Context, displayName, configurationID string, size int,
		placements []OCIPoolPlacement, tags map[string]string,
	) (*OCIInstancePool, error)
	GetInstancePool(ctx context.Context, id string) (*OCIInstancePool, error)
	ListInstancePools(ctx context.Context, compartmentID string) ([]OCIInstancePool, error)
	UpdateInstancePool(ctx context.Context, id string, upd OCIUpdate, size int) (*OCIInstancePool, error)
	TerminateInstancePool(ctx context.Context, id string) error
	InstancePoolAction(ctx context.Context, id, action string) (*OCIInstancePool, error)
	ListInstancePoolInstances(ctx context.Context, id string) ([]OCIPoolInstance, error)
}
