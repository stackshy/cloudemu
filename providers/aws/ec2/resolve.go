package ec2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ResolveInstance returns ref when it is an EC2 instance id (i-...) this service holds.
func (m *Mock) ResolveInstance(_ context.Context, ref string) (string, error) {
	if !m.instances.Has(ref) {
		return "", cerrors.Newf(cerrors.NotFound, "instance %s not found", ref)
	}

	return ref, nil
}
