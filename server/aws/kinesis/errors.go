package kinesis

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	kinesisdriver "github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// typeResourceInUse answers more than one error.
const typeResourceInUse = "ResourceInUseException"

// errorTable holds the Kinesis exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeResourceInUse},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: kinesisdriver.ExInvalidArgument},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeResourceInUse},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: typeResourceInUse},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			kinesisdriver.ExExpiredIterator,
			kinesisdriver.ExInvalidArgument,
			kinesisdriver.ExLimitExceeded,
			kinesisdriver.ExValidation,
		},
	})})
}

// streamErrorTable holds the exceptions of the SubscribeToShard event stream,
// which models its internal failure.
func streamErrorTable() wire.Table[awsjson.Entry] {
	return errorTable().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal: {Status: http.StatusInternalServerError, Type: "InternalFailureException"},
	}})
}

// writeErr maps a driver error to the closest Kinesis JSON error type, honoring
// a tagged driver.APIError exception when present.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *kinesisdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
