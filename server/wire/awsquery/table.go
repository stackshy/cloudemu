package awsquery

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Entry is how a query service answers one error: the HTTP status and the
// error code. The fault type of the envelope follows from the status.
type Entry struct {
	Status int
	Code   string
}

// Reasons returns the entries of the reasons that are error codes themselves,
// listed by the status they answer with.
func Reasons(codes map[int][]string) map[string]Entry {
	return wire.Reasons(codes, func(status int, code string) Entry { return Entry{Status: status, Code: code} })
}

// Codes that answer more than one error.
const (
	codeValidationError = "ValidationError"
	codeInvalidAction   = "InvalidAction"
	codeIncorrectState  = "IncorrectState"
)

// Reasons of a query request that names no action the server can look up.
const (
	// ReasonInvalidRequest is a form that does not parse.
	ReasonInvalidRequest = "InvalidRequest"
	// ReasonMissingAction is a form without an Action.
	ReasonMissingAction = "MissingAction"
)

// QueryErrors holds the answers every awsQuery service shares. A service
// replaces the codes its own API reference documents.
// https://docs.aws.amazon.com/IAM/latest/APIReference/CommonErrors.html
func QueryErrors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, "ResourceNotFound"},
		cerrors.AlreadyExists:      {http.StatusBadRequest, "AlreadyExists"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, codeValidationError},
		cerrors.FailedPrecondition: {http.StatusBadRequest, codeValidationError},
		cerrors.PermissionDenied:   {http.StatusForbidden, "AccessDenied"},
		cerrors.Throttled:          {http.StatusBadRequest, "Throttling"},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalFailure"},
		cerrors.Unimplemented:      {http.StatusBadRequest, codeInvalidAction},
		cerrors.ResourceExhausted:  {http.StatusBadRequest, "LimitExceeded"},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, "ServiceUnavailable"},
		cerrors.Unauthenticated:    {http.StatusForbidden, "InvalidClientTokenId"},
		cerrors.Aborted:            {http.StatusConflict, "ConcurrentModification"},
	}, Reasons: Reasons(map[int][]string{http.StatusBadRequest: {ReasonInvalidRequest, ReasonMissingAction}})}
}

// EC2Errors holds the EC2 answers. The caller replaces the codes that name a
// resource type, such as InvalidVpcID.NotFound.
// https://docs.aws.amazon.com/AWSEC2/latest/APIReference/errors-overview.html
func EC2Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusBadRequest, "InvalidID"},
		cerrors.AlreadyExists:      {http.StatusBadRequest, "ResourceAlreadyExists"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, "InvalidParameterValue"},
		cerrors.FailedPrecondition: {http.StatusBadRequest, codeIncorrectState},
		cerrors.PermissionDenied:   {http.StatusForbidden, "UnauthorizedOperation"},
		cerrors.Throttled:          {http.StatusServiceUnavailable, "RequestLimitExceeded"},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalError"},
		cerrors.Unimplemented:      {http.StatusBadRequest, codeInvalidAction},
		cerrors.ResourceExhausted:  {http.StatusBadRequest, "ResourceLimitExceeded"},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, "Unavailable"},
		cerrors.Unauthenticated:    {http.StatusUnauthorized, "AuthFailure"},
		cerrors.Aborted:            {http.StatusBadRequest, codeIncorrectState},
	}}
}

// WriteEC2CErr writes the answer errs holds for err as an EC2 error.
func WriteEC2CErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	writeEC2Entry(w, errs.Resolve(err), cerrors.Message(err))
}

// WriteQueryCErr writes the answer errs holds for err as an awsQuery error in
// the service's XML namespace.
func WriteQueryCErr(w http.ResponseWriter, namespace string, errs wire.Table[Entry], err error) {
	WriteQueryEntry(w, namespace, errs.Resolve(err), cerrors.Message(err))
}

// WriteRequestCErr writes the shared answer for an error of a request that no
// handler answers.
func WriteRequestCErr(w http.ResponseWriter, r *http.Request, err error) {
	WriteRequestEntry(w, r, QueryErrors().Resolve(err), cerrors.Message(err))
}
