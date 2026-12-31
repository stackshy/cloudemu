package nosql

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Operation and entity types of a NoSQL work request. NoSQL's
// OperationTypeEnum has no index or compartment entries; those report as
// UPDATE_TABLE.
const (
	operationCreateTable = "CREATE_TABLE"
	operationUpdateTable = "UPDATE_TABLE"
	operationDeleteTable = "DELETE_TABLE"

	entityTable = "table"
	entityIndex = "index"
)

// The describe functions of the methods marked //cloudemu:operation.

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createOCITableOperation(_ context.Context, _ driver.OCITableSpec, out *driver.OCITable) (opdriver.Start, bool) {
	return m.tableWork(operationCreateTable, ociwork.Created, entityTable, out), true
}

func (m *Mock) updateOCITableOperation(
	_ context.Context, _, _ string, _ driver.OCITableUpdate, out *driver.OCITable,
) (opdriver.Start, bool) {
	return m.tableWork(operationUpdateTable, ociwork.Updated, entityTable, out), true
}

func (m *Mock) deleteOCITableOperation(_ context.Context, _, _ string, _ bool, out *driver.OCITable) (opdriver.Start, bool) {
	return m.tableWork(operationDeleteTable, ociwork.Deleted, entityTable, out), true
}

func (m *Mock) changeOCITableCompartmentOperation(_ context.Context, _, _, _ string, out *driver.OCITable) (opdriver.Start, bool) {
	return m.tableWork(operationUpdateTable, ociwork.Updated, entityTable, out), true
}

func (m *Mock) createOCIIndexOperation(
	ctx context.Context, compartmentID, nameOrID string, _ driver.OCIIndexSpec, _ bool, _ *driver.OCIIndex,
) (opdriver.Start, bool) {
	return m.indexWork(ctx, ociwork.Created, compartmentID, nameOrID)
}

func (m *Mock) deleteOCIIndexOperation(
	ctx context.Context, compartmentID, nameOrID, _ string, _ bool,
) (opdriver.Start, bool) {
	return m.indexWork(ctx, ociwork.Deleted, compartmentID, nameOrID)
}

// indexWork names the table, not the index, which has no OCID.
func (m *Mock) indexWork(ctx context.Context, action, compartmentID, nameOrID string) (opdriver.Start, bool) {
	t, err := m.GetOCITable(ctx, compartmentID, nameOrID)
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.tableWork(operationUpdateTable, action, entityIndex, t), true
}

func (m *Mock) tableWork(operation, action, entity string, t *driver.OCITable) opdriver.Start {
	return ociwork.Request(m.opts, "nosql", t.CompartmentID, operation,
		opdriver.Resource{Type: entity, ID: t.ID, Action: action})
}
