package acm

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	acmdriver "github.com/stackshy/cloudemu/v2/services/acm/driver"
)

// errorTable holds the ACM exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "ResourceInUseException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConflictException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			acmdriver.ExInvalidArn,
			acmdriver.ExInvalidDomainValidationOptions,
			acmdriver.ExInvalidParameter,
			acmdriver.ExInvalidState,
			acmdriver.ExRequestInProgress,
			acmdriver.ExTooManyTags,
		},
	})})
}

// writeErr maps a driver error to the closest ACM JSON error type. Errors
// tagged with a specific ACM exception (via driver.APIError) take precedence so
// distinct exceptions like InvalidArnException / InvalidParameterException /
// InvalidStateException surface as themselves rather than a generic code map.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *acmdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
