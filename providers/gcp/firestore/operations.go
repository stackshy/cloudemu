package firestore

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// operation describes an operation of the given type in a database. result and
// detail are driver values, nil when the operation has none.
func (m *Mock) operation(parent, opType, target string, result, detail any) (opdriver.Start, bool) {
	s := opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.FirestoreOperationService, Parent: parent, Type: opType, Target: target,
	}

	for _, part := range []struct {
		to *json.RawMessage
		v  any
	}{{&s.Result, result}, {&s.Detail, detail}} {
		if part.v == nil {
			continue
		}

		raw, err := json.Marshal(part.v)
		if err != nil {
			return opdriver.Start{}, false
		}

		*part.to = raw
	}

	return s, true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createFirestoreDatabaseOperation(
	_ context.Context, _ driver.FirestoreDatabase, out *driver.FirestoreDatabase,
) (opdriver.Start, bool) {
	return m.operation(out.Name(), driver.FirestoreCreateDatabase, out.Name(), out, nil)
}

func (m *Mock) updateFirestoreDatabaseOperation(
	_ context.Context, _, _ string, _ driver.FirestoreDatabaseUpdate, out *driver.FirestoreDatabase,
) (opdriver.Start, bool) {
	return m.operation(out.Name(), driver.FirestoreUpdateDatabase, out.Name(), out, nil)
}

func (m *Mock) deleteFirestoreDatabaseOperation(
	_ context.Context, _, _, _ string, out *driver.FirestoreDatabase,
) (opdriver.Start, bool) {
	return m.operation(out.Name(), driver.FirestoreDeleteDatabase, out.Name(), out, nil)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createFirestoreIndexOperation(
	_ context.Context, _ driver.FirestoreIndex, out *driver.FirestoreIndex,
) (opdriver.Start, bool) {
	return m.operation(driver.FirestoreDatabaseName(out.Project, out.Database), driver.FirestoreCreateIndex, out.Name(), out, nil)
}

func (m *Mock) updateFirestoreFieldOperation(
	_ context.Context, _ driver.FirestoreFieldRef, _ driver.FirestoreFieldUpdate, out *driver.FirestoreField,
) (opdriver.Start, bool) {
	return m.operation(driver.FirestoreDatabaseName(out.Project, out.Database), driver.FirestoreUpdateField, out.Name(), out, nil)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) finishFirestoreTransferOperation(_ context.Context, t driver.FirestoreTransfer) (opdriver.Start, bool) {
	opType := driver.FirestoreExportDocuments
	if t.Import {
		opType = driver.FirestoreImportDocuments
	}

	name := driver.FirestoreDatabaseName(t.Project, t.Database)

	return m.operation(name, opType, name, nil, t)
}
