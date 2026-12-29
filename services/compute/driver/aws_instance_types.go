package driver

import "context"

// InstanceTypeSpec is the profile of an AWS EC2 instance type.
type InstanceTypeSpec struct {
	Name        string
	VCPUs       int
	MemoryMiB   int
	ClockGHz    float64
	NetworkPerf string
	MaxENIs     int
	IPsPerENI   int
}

// InstanceTypeDescriber is an OPTIONAL capability, discovered by type assertion:
// AWS EC2 describes its instance types.
type InstanceTypeDescriber interface {
	// DescribeInstanceTypes returns the named types in the order of names, or
	// every known type when names is empty. An unknown name is InvalidArgument.
	DescribeInstanceTypes(ctx context.Context, names []string) ([]InstanceTypeSpec, error)
}
