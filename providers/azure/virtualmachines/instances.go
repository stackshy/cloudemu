package virtualmachines

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// ResolveInstance finds a VM by its Azure resource id, which is compared
// without case like every ARM id, or by its driver id. A deleted VM has no
// resource id any more.
func (m *Mock) ResolveInstance(_ context.Context, ref string) (string, error) {
	if m.instances.Has(ref) {
		return ref, nil
	}

	for id, inst := range m.instances.All() {
		if inst.State != driver.StateTerminated && strings.EqualFold(m.clientID(inst), strings.TrimSuffix(ref, "/")) {
			return id, nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "instance %s not found", ref)
}

// clientID is the resource id the ARM API returns for inst, in the
// subscription the VM was created in.
func (m *Mock) clientID(inst *instanceData) string {
	if sub := inst.Tags[subTag]; sub != "" {
		return armResourceIDIn(sub, inst)
	}

	return m.armResourceID(inst)
}
