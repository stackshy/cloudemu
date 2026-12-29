package filestore

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation. Result is
// the instance the call returned; a delete has none.

func (m *Mock) createInstanceOperation(
	_ context.Context, _ *driver.InstanceConfig, out *driver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation("create", out)
}

func (m *Mock) updateInstanceOperation(
	_ context.Context, _ string, _ *driver.InstancePatch, out *driver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation("update", out)
}

func (m *Mock) restoreInstanceOperation(
	_ context.Context, _ driver.RestoreConfig, out *driver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation("restore", out)
}

func (m *Mock) deleteInstanceOperation(_ context.Context, name string) (opdriver.Start, bool) {
	return m.operation("delete", name), true
}

func (m *Mock) instanceOperation(verb string, inst *driver.Instance) (opdriver.Start, bool) {
	raw, err := json.Marshal(inst)
	if err != nil {
		return opdriver.Start{}, false
	}

	s := m.operation(verb, inst.Name)
	s.Result = raw

	return s, true
}

func (m *Mock) operation(verb, target string) opdriver.Start {
	parent, _, _ := strings.Cut(target, instancesPath)

	return opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.clock.Now()),
		Service: driver.OperationService,
		Parent:  parent,
		Type:    verb,
		Target:  target,
	}
}
