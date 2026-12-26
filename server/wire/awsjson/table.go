package awsjson

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Entry is how a JSON service answers one error: the HTTP status and the
// exception name.
type Entry struct {
	Status int
	Type   string
}

// typeConflict answers more than one error.
const typeConflict = "ConflictException"

// RESTErrors holds the answers the restJson1 services share, whose status
// tells the kind of fault. A service replaces the codes its own API reference
// documents and writes the entry in its own error body.
// https://docs.aws.amazon.com/grafana/latest/APIReference/API_ListWorkspaces.html
func RESTErrors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: "ResourceNotFoundException"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: typeConflict},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "ValidationException"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Type: typeConflict},
		cerrors.PermissionDenied:   {Status: http.StatusForbidden, Type: "AccessDeniedException"},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: "ThrottlingException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerException"},
		cerrors.Unimplemented:      {Status: http.StatusNotFound, Type: "UnknownOperationException"},
		cerrors.ResourceExhausted:  {Status: http.StatusPaymentRequired, Type: "ServiceQuotaExceededException"},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: "ServiceUnavailableException"},
		cerrors.Unauthenticated:    {Status: http.StatusForbidden, Type: "UnrecognizedClientException"},
		cerrors.Aborted:            {Status: http.StatusConflict, Type: typeConflict},
	}}
}
