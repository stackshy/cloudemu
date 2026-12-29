package resourcemanager

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

func invalid(format string, a ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, a...)
}

// writeCErr writes a driver error. A project in the wrong lifecycle state is
// HTTP 400 here, not the 409 of the shared mapping.
//
// A missing project answers as one the caller may not see.
// https://cloud.google.com/iam/docs/permission-error-messages
func writeCErr(w http.ResponseWriter, err error) {
	if cerrors.ReasonOf(err) == driver.ReasonProjectNotFound {
		err = cerrors.New(cerrors.PermissionDenied, "The caller does not have permission")
	}

	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteCErr(w, wire.WithReason(err, gcprest.ReasonStateNotMet))
		return
	}

	gcprest.WriteCErr(w, err)
}
