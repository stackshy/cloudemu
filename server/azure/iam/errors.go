package iam

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// errorTable holds the ARM codes of err that differ from the shared ones. The
// reason of an error that has one is its ARM error code.
func errorTable(err error) wire.Table[azurearm.Entry] {
	own := wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "ResourceNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "ResourceAlreadyExists"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidArgument"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "Conflict"},
	}}

	code, reason := cerrors.GetCode(err), cerrors.ReasonOf(err)
	if e, ok := own.Codes[code]; ok && reason != "" {
		e.Code = reason
		own.Codes[code] = e
	}

	return azurearm.Errors().With(own)
}

// roleAssignmentPutErrors holds the codes of a rejected role assignment PUT.
func roleAssignmentPutErrors(err error) wire.Table[azurearm.Entry] {
	return errorTable(err).With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "RoleAssignmentExists"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: "RoleAssignmentUpdateNotPermitted"},
	}})
}

// writeCErr maps canonical cloudemu errors to ARM JSON error responses.
func writeCErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(err), err)
}

func writeRoleAssignmentPutErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, roleAssignmentPutErrors(err), err)
}
