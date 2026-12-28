package awsjson

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Entry is how a JSON service answers one error: the HTTP status and the
// exception name. QueryCode is the "<legacy code>;Sender" value of the
// X-Amzn-Query-Error header, for a service that once spoke the query protocol.
type Entry struct {
	Status    int
	Type      string
	QueryCode string
}

// Reasons returns the entries of the reasons that are exception names
// themselves, listed by the status they answer with.
func Reasons(types map[int][]string) map[string]Entry {
	return wire.Reasons(types, func(status int, name string) Entry { return Entry{Status: status, Type: name} })
}

// Names that answer more than one error.
const (
	typeConflict          = "ConflictException"
	typeNotFound          = "ResourceNotFoundException"
	typeValidation        = "ValidationException"
	typeAccessDenied      = "AccessDeniedException"
	typeThrottling        = "ThrottlingException"
	typeUnknownOperation  = "UnknownOperationException"
	typeUnrecognizedToken = "UnrecognizedClientException"
)

// Errors holds the answers the awsJson1.0 and awsJson1.1 services share: a
// caller fault is a 400 whatever its kind. A service replaces the codes its
// own API reference documents.
// https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/CommonErrors.html
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: typeNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeConflict},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeValidation},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeConflict},
		cerrors.PermissionDenied:   {Status: http.StatusBadRequest, Type: typeAccessDenied},
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: typeThrottling},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalFailure"},
		cerrors.Unimplemented:      {Status: http.StatusBadRequest, Type: typeUnknownOperation},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "LimitExceededException"},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: "ServiceUnavailable"},
		cerrors.Unauthenticated:    {Status: http.StatusBadRequest, Type: typeUnrecognizedToken},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConcurrentModificationException"},
	}}
}

// RESTErrors holds the answers the restJson1 services share, whose status
// tells the kind of fault. A service replaces the codes its own API reference
// documents and writes the entry in its own error body.
// https://docs.aws.amazon.com/grafana/latest/APIReference/API_ListWorkspaces.html
func RESTErrors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: typeNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: typeConflict},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeValidation},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Type: typeConflict},
		cerrors.PermissionDenied:   {Status: http.StatusForbidden, Type: typeAccessDenied},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: typeThrottling},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerException"},
		cerrors.Unimplemented:      {Status: http.StatusNotFound, Type: typeUnknownOperation},
		cerrors.ResourceExhausted:  {Status: http.StatusPaymentRequired, Type: "ServiceQuotaExceededException"},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: "ServiceUnavailableException"},
		cerrors.Unauthenticated:    {Status: http.StatusForbidden, Type: typeUnrecognizedToken},
		cerrors.Aborted:            {Status: http.StatusConflict, Type: typeConflict},
	}}
}

// WriteCErr writes err as the service answers it: errs holds the shared
// answers with the service's own ones.
func WriteCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)

	if e.QueryCode != "" {
		writeErrorQueryCompat(w, e, cerrors.Message(err))
		return
	}

	WriteErrorFields(w, e, cerrors.Message(err), nil)
}
