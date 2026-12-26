package vpc

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// errorTable holds the answers of the network resources that differ from the
// shared ones.
func errorTable() wire.Table[gcprest.Entry] {
	return gcprest.Errors().With(wire.Table[gcprest.Entry]{Codes: map[cerrors.Code]gcprest.Entry{
		cerrors.FailedPrecondition: {HTTP: http.StatusPreconditionFailed, Reason: "conditionNotMet"},
		cerrors.ResourceExhausted:  {HTTP: http.StatusBadRequest, Reason: "quotaExceeded"},
	}})
}

// deleteErrors is errorTable for a delete, where a failed precondition means
// another resource still uses this one.
func deleteErrors() wire.Table[gcprest.Entry] {
	return errorTable().With(wire.Table[gcprest.Entry]{Codes: map[cerrors.Code]gcprest.Entry{
		cerrors.FailedPrecondition: {HTTP: http.StatusBadRequest, Reason: "resourceInUseByAnotherResource"},
	}})
}
