package driver

import "context"

// The interfaces in this file are OPTIONAL capabilities, discovered by type
// assertion: how AWS EC2 launches instances.

// LaunchChecker checks the parts of a launch request that the config of the
// launch no longer shows.
type LaunchChecker interface {
	// CheckInstanceCounts checks the MinCount and MaxCount of RunInstances.
	CheckInstanceCounts(ctx context.Context, minCount, maxCount int) error
	// CheckLaunchSource refuses an Auto Scaling group that names nothing to
	// launch its instances from.
	CheckLaunchSource(ctx context.Context, src *LaunchSource) error
}

// LaunchSource is what an Auto Scaling group launches its instances from.
type LaunchSource struct {
	LaunchConfigurationName string
	LaunchTemplateName      string
	LaunchTemplateID        string
	InstanceID              string
	// MixedInstances says that the request has a MixedInstancesPolicy.
	MixedInstances bool
}

// LaunchTemplateResolver returns what a launch inherits from a launch template,
// named by its name or its id. An empty version is the default version.
type LaunchTemplateResolver interface {
	LaunchTemplateInstanceConfig(ctx context.Context, name, id, version string) (InstanceConfig, error)
}

// InstanceChecker refuses the id of an instance that does not exist, for a call
// of another service that names one.
type InstanceChecker interface {
	CheckInstanceExists(ctx context.Context, instanceID string) error
}
