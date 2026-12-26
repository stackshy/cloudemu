package cloudsql

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	statusAlreadyExists      = "ALREADY_EXISTS"
	statusFailedPrecondition = "FAILED_PRECONDITION"

	reasonInvalid   = "invalid"
	reasonConflict  = "conflict"
	reasonStaleData = "staleData"
)

// errorTable holds the Cloud SQL answers that differ from the shared ones. The
// errors[0] reason follows the HTTP status.
func errorTable() wire.Table[gcprest.Entry] {
	return gcprest.RPCErrors().With(wire.Table[gcprest.Entry]{
		Codes: map[cerrors.Code]gcprest.Entry{
			cerrors.AlreadyExists:      {HTTP: http.StatusConflict, Status: statusAlreadyExists, Reason: reasonConflict},
			cerrors.FailedPrecondition: {HTTP: http.StatusBadRequest, Status: statusFailedPrecondition, Reason: reasonInvalid},
			cerrors.Aborted:            {HTTP: http.StatusConflict, Status: "ABORTED", Reason: reasonConflict},
		},
		Reasons: map[string]gcprest.Entry{
			reasonStaleData: {HTTP: http.StatusPreconditionFailed, Status: statusFailedPrecondition, Reason: reasonStaleData},
		},
	})
}

// instanceErrors is errorTable for a request about an instance itself: a
// missing or taken instance carries Cloud SQL's own reason. The Terraform
// google provider retries every Cloud SQL 409 unless the body says
// instanceAlreadyExists.
func instanceErrors() wire.Table[gcprest.Entry] {
	return errorTable().With(wire.Table[gcprest.Entry]{Codes: map[cerrors.Code]gcprest.Entry{
		cerrors.NotFound:      {HTTP: http.StatusNotFound, Status: "NOT_FOUND", Reason: "instanceDoesNotExist"},
		cerrors.AlreadyExists: {HTTP: http.StatusConflict, Status: statusAlreadyExists, Reason: "instanceAlreadyExists"},
	}})
}

func writeErr(w http.ResponseWriter, err error) { writeTableErr(w, errorTable(), err) }

func writeInstanceErr(w http.ResponseWriter, err error) { writeTableErr(w, instanceErrors(), err) }

func writeTableErr(w http.ResponseWriter, errs wire.Table[gcprest.Entry], err error) {
	if errors.Is(err, rdsdriver.ErrSettingsVersionMismatch) {
		err = wire.WithReason(err, reasonStaleData)
	}

	e := errs.Resolve(err)
	writeErrorReason(w, e.HTTP, e.Status, e.Reason, cerrors.Message(err))
}
