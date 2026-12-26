package driver

import "context"

// InstanceResolver is an optional capability: finding an instance by any id
// its clients see, which is not always the id this driver uses. Discovered by
// type assertion.
type InstanceResolver interface {
	// ResolveInstance returns the driver id of the instance ref names, for use
	// with DescribeInstances. It takes an EC2 instance id, an Azure VM resource
	// id, a GCP selfLink, resource path or numeric id, or an OCI OCID, and
	// always the driver id itself. No such instance is a NotFound error.
	ResolveInstance(ctx context.Context, ref string) (id string, err error)
}
