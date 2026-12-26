package topology

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Engine evaluates network topology and connectivity between cloud resources.
type Engine struct {
	compute    computedriver.Compute
	networking netdriver.Networking
	dns        dnsdriver.DNS
}

// New creates a new topology Engine that reads state from the provided
// compute, networking, and DNS services. dns is nil for a cloud whose DNS is
// not emulated; Resolve then returns an Unimplemented error.
func New(
	compute computedriver.Compute,
	networking netdriver.Networking,
	dns dnsdriver.DNS,
) *Engine {
	return &Engine{
		compute:    compute,
		networking: networking,
		dns:        dns,
	}
}

// ClaimInstance returns the id the compute service knows an instance by. ref
// is any form of the id its clients see when the service implements
// InstanceResolver, and that id itself when it does not. An instance the
// service does not hold is a NotFound error.
func (e *Engine) ClaimInstance(ctx context.Context, ref string) (string, error) {
	if r, ok := e.compute.(computedriver.InstanceResolver); ok {
		return r.ResolveInstance(ctx, ref)
	}

	instances, err := e.compute.DescribeInstances(ctx, []string{ref}, nil,
		computedriver.DescribeInstancesOptions{IncludeManagedResources: true})
	if err != nil {
		return "", err
	}

	if len(instances) == 0 {
		return "", cerrors.Newf(cerrors.NotFound, "instance %s not found", ref)
	}

	return instances[0].ID, nil
}
