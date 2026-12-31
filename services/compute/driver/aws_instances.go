package driver

import "context"

// The interfaces in this file are OPTIONAL capabilities, discovered by type
// assertion.

// InstanceAttributer reads and writes the attributes of an AWS EC2 instance,
// such as disableApiTermination and sourceDestCheck.
type InstanceAttributer interface {
	SetInstanceAttribute(ctx context.Context, id, name, value string) error
	GetInstanceAttribute(ctx context.Context, id, name string) (string, error)
	SetInstanceSecurityGroups(ctx context.Context, id string, groupIDs []string) error
}

// ConsoleOutputReader reads the console output of an AWS EC2 instance.
type ConsoleOutputReader interface {
	ConsoleOutput(ctx context.Context, instanceID string) (*ConsoleOutput, error)
}

// ImageOptionsCreator is CreateImage with what only AWS EC2 has: NoReboot and
// changes to the block device mappings. dotSetDevices names the devices whose
// DeleteOnTermination the request set.
type ImageOptionsCreator interface {
	CreateImageWithOptions(
		ctx context.Context, cfg ImageConfig, noReboot bool,
		overrides []ImageBlockDeviceMapping, noDevices, dotSetDevices []string,
	) (*ImageInfo, error)
}

// ResourceTagger tags instances, volumes, snapshots and images by their id.
type ResourceTagger interface {
	TagResource(ctx context.Context, id string, tags map[string]string) error
	UntagResource(ctx context.Context, id string, keys []string) error
}

// ResourceTagReader returns the tags of one resource, NotFound when it does not
// exist.
type ResourceTagReader interface {
	ResourceTags(ctx context.Context, id string) (map[string]string, error)
}
