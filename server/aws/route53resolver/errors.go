package route53resolver

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// errorTable holds the Route 53 Resolver exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ResourceExistsException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "InvalidRequestException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServiceErrorException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: driver.ExceptionConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			driver.ExceptionConflict,
			driver.ExceptionInvalidNextToken,
			driver.ExceptionResourceInUse,
			driver.ExceptionValidation,
		},
	})})
}

// writeErr maps a canonical cloudemu error to the closest Route 53 Resolver
// exception. The service uses AWS JSON 1.1, so the SDK keys off the "__type"
// body written by awsjson.WriteError to select the typed error.
func writeErr(w http.ResponseWriter, err error) {
	var typed *driver.TypedError
	if stderrors.As(err, &typed) {
		err = wire.WithReason(err, typed.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
