package tablestorage

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

// codeUpdateCondition is a failed If-Match.
const codeUpdateCondition = "UpdateConditionNotSatisfied"

// errorTable holds the Table Storage codes that differ from the shared ones.
// https://learn.microsoft.com/en-us/rest/api/storageservices/table-service-error-codes
func errorTable() wire.Table[azurestorage.Entry] {
	return azurestorage.Errors().With(wire.Table[azurestorage.Entry]{Codes: map[cerrors.Code]azurestorage.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "EntityNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "EntityAlreadyExists"},
		cerrors.FailedPrecondition: {Status: http.StatusPreconditionFailed, Code: codeUpdateCondition},
		cerrors.Aborted:            {Status: http.StatusPreconditionFailed, Code: codeUpdateCondition},
	}})
}

// withReason returns err with its table code: a missing table and a missing
// entity have their own.
func withReason(err error) error {
	if errors.Is(err, driver.ErrTableNotFound) {
		return wire.WithReason(err, azurestorage.ReasonTableNotFound)
	}

	return err
}

// writeErr maps CloudEmu canonical errors to Azure Table HTTP errors.
func writeErr(w http.ResponseWriter, err error) {
	azurestorage.WriteTableCErr(w, errorTable(), withReason(err))
}
