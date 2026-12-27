package cloudtrail

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	ctdriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// errorTable holds the CloudTrail exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Type: "ResourceAlreadyExistsException"},
		cerrors.InvalidArgument:   {Status: http.StatusBadRequest, Type: ctdriver.ExInvalidParameter},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: "InternalFailureException"},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: "ServiceQuotaExceededException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			ctdriver.ExChannelARNInvalid,
			ctdriver.ExChannelAlreadyExists,
			ctdriver.ExChannelNotFound,
			ctdriver.ExCloudTrailARNInvalid,
			ctdriver.ExEventDataStoreARNInvalid,
			ctdriver.ExEventDataStoreAlreadyEx,
			ctdriver.ExEventDataStoreNotFound,
			ctdriver.ExEDSTerminationProtected,
			ctdriver.ExImportNotFound,
			ctdriver.ExInvalidEDSStatus,
			ctdriver.ExInvalidParameter,
			ctdriver.ExInvalidTrailName,
			ctdriver.ExQueryIDNotFound,
			ctdriver.ExResourceNotFound,
			ctdriver.ExResourcePolicyNotFound,
			ctdriver.ExS3BucketDoesNotExist,
			ctdriver.ExTrailAlreadyExists,
			ctdriver.ExTrailNotFound,
		},
	})})
}

// writeErr maps a driver error to the closest CloudTrail JSON error type. Errors
// tagged with a specific CloudTrail exception (via driver.APIError) take
// precedence so distinct exceptions surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *ctdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
