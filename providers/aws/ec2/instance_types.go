package ec2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.InstanceTypeDescriber = (*Mock)(nil)

// instanceTypes returns the common instance types with their published specs.
//
//nolint:mnd // the table is the documentation of its numbers
func instanceTypes() []driver.InstanceTypeSpec {
	return []driver.InstanceTypeSpec{
		{Name: "t2.micro", VCPUs: 1, MemoryMiB: 1024, ClockGHz: 3.3, NetworkPerf: "Low to Moderate", MaxENIs: 2, IPsPerENI: 2},
		{Name: "t2.small", VCPUs: 1, MemoryMiB: 2048, ClockGHz: 3.3, NetworkPerf: "Low to Moderate", MaxENIs: 3, IPsPerENI: 4},
		{Name: "t3.micro", VCPUs: 2, MemoryMiB: 1024, ClockGHz: 3.1, NetworkPerf: "Up to 5 Gigabit", MaxENIs: 2, IPsPerENI: 2},
		{Name: "t3.small", VCPUs: 2, MemoryMiB: 2048, ClockGHz: 3.1, NetworkPerf: "Up to 5 Gigabit", MaxENIs: 3, IPsPerENI: 4},
		{Name: "t3.medium", VCPUs: 2, MemoryMiB: 4096, ClockGHz: 3.1, NetworkPerf: "Up to 5 Gigabit", MaxENIs: 3, IPsPerENI: 6},
		{Name: "m5.large", VCPUs: 2, MemoryMiB: 8192, ClockGHz: 3.1, NetworkPerf: "Up to 10 Gigabit", MaxENIs: 3, IPsPerENI: 10},
		{Name: "m5.xlarge", VCPUs: 4, MemoryMiB: 16384, ClockGHz: 3.1, NetworkPerf: "Up to 10 Gigabit", MaxENIs: 4, IPsPerENI: 15},
		{Name: "c5.large", VCPUs: 2, MemoryMiB: 4096, ClockGHz: 3.4, NetworkPerf: "Up to 10 Gigabit", MaxENIs: 3, IPsPerENI: 10},
		{Name: "r5.large", VCPUs: 2, MemoryMiB: 16384, ClockGHz: 3.1, NetworkPerf: "Up to 10 Gigabit", MaxENIs: 3, IPsPerENI: 10},
	}
}

// DescribeInstanceTypes implements driver.InstanceTypeDescriber.
func (*Mock) DescribeInstanceTypes(_ context.Context, names []string) ([]driver.InstanceTypeSpec, error) {
	all := instanceTypes()
	if len(names) == 0 {
		return all, nil
	}

	byName := make(map[string]driver.InstanceTypeSpec, len(all))
	for _, spec := range all {
		byName[spec.Name] = spec
	}

	out := make([]driver.InstanceTypeSpec, 0, len(names))

	for _, name := range names {
		spec, ok := byName[name]
		if !ok {
			return nil, cerrors.NewReason(cerrors.InvalidArgument, "InvalidInstanceType", "The instance type '"+name+"' is not supported")
		}

		out = append(out, spec)
	}

	return out, nil
}
