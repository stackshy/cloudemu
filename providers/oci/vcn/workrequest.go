package vcn

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation.

func (m *Mock) addVCNCIDROperation(_ context.Context, vcnID, _ string) (opdriver.Start, bool) {
	return m.work("ADD_VCN_CIDR", vcnID), true
}

func (m *Mock) removeVCNCIDROperation(_ context.Context, vcnID, _ string) (opdriver.Start, bool) {
	return m.work("REMOVE_VCN_CIDR", vcnID), true
}

func (m *Mock) changeCompartmentOperation(_ context.Context, id, _ string) (opdriver.Start, bool) {
	return m.work("CHANGE_"+strings.ToUpper(idgen.OCIDType(id))+"_COMPARTMENT", id), true
}

// work describes a change of the resource id, listed in its compartment.
func (m *Mock) work(operation, id string) opdriver.Start {
	return ociwork.Request(m.opts, "vcn", m.Scope(id).Compartment, operation,
		opdriver.Resource{Type: idgen.OCIDType(id), ID: id, Action: ociwork.Updated})
}
