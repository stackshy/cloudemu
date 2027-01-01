package driver

import "context"

// The interfaces in this file are OPTIONAL capabilities, discovered by type
// assertion: how AWS EC2 launches instances.

// LaunchChecker is an OPTIONAL capability, discovered by type assertion. AWS EC2
// checks the counts of a launch before the launch template it names. RunInstances
// checks them again.
type LaunchChecker interface {
	// CheckInstanceCounts checks the MinCount and MaxCount of RunInstances.
	CheckInstanceCounts(ctx context.Context, minCount, maxCount int) error
}

// LaunchTemplateResolver returns what a launch inherits from a launch template,
// named by its name or its id. An empty version is the default version.
type LaunchTemplateResolver interface {
	LaunchTemplateInstanceConfig(ctx context.Context, name, id, version string) (InstanceConfig, error)
}
