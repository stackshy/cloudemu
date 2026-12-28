package cloudwatchlogs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// typeServiceUnavailable answers more than one error.
const typeServiceUnavailable = "ServiceUnavailableException"

// codeMalformedQuery answers a query that does not compile.
const codeMalformedQuery = "MalformedQueryException"

// errorTable holds the CloudWatch Logs exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ResourceAlreadyExistsException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "InvalidOperationException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: typeServiceUnavailable},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: typeServiceUnavailable},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "OperationAbortedException"},
	}, Reasons: awsjson.Reasons(map[int][]string{http.StatusBadRequest: {codeMalformedQuery}})})
}

// writeErr maps canonical cloudemu errors to CloudWatch Logs JSON error
// responses. Like the other AWS JSON 1.1 services, errors are HTTP 400 with a
// "__type" body the SDK maps to a typed exception.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
