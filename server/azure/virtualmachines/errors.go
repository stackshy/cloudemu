package virtualmachines

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// deleteErrors holds the answer to a delete of a resource that is still in use.
func deleteErrors(conflictCode string) wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: conflictCode},
	}})
}

// writeDeleteResult answers a delete: 200 when it removed the resource, 204
// when there was nothing to remove (ARM deletes are idempotent), and 409 with
// conflictCode when the resource still has children.
func writeDeleteResult(w http.ResponseWriter, err error, conflictCode string) {
	if err == nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	if cerrors.IsNotFound(err) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	azurearm.WriteCErrFrom(w, deleteErrors(conflictCode), err)
}
