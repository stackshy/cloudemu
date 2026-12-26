// Package distribution writes the error responses of the OCI Distribution
// Specification, which the container registries answer with.
package distribution

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Entry is how a registry answers one error: the HTTP status and the code of
// errors[0].
type Entry struct {
	Status int
	Code   string
}

// Codes that answer more than one error.
const (
	codeDenied          = "DENIED"
	codeTooManyRequests = "TOOMANYREQUESTS"
	codeUnsupported     = "UNSUPPORTED"
)

// Errors holds the answers the registries share. A registry replaces the codes
// its own reference documents.
// https://github.com/opencontainers/distribution-spec/blob/main/spec.md#error-codes
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, "NAME_UNKNOWN"},
		cerrors.AlreadyExists:      {http.StatusConflict, codeDenied},
		cerrors.InvalidArgument:    {http.StatusBadRequest, codeUnsupported},
		cerrors.FailedPrecondition: {http.StatusConflict, codeDenied},
		cerrors.PermissionDenied:   {http.StatusForbidden, codeDenied},
		cerrors.Throttled:          {http.StatusTooManyRequests, codeTooManyRequests},
		cerrors.Internal:           {http.StatusInternalServerError, "UNKNOWN"},
		cerrors.Unimplemented:      {http.StatusMethodNotAllowed, codeUnsupported},
		cerrors.ResourceExhausted:  {http.StatusTooManyRequests, codeTooManyRequests},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, "UNAVAILABLE"},
		cerrors.Unauthenticated:    {http.StatusUnauthorized, "UNAUTHORIZED"},
		cerrors.Aborted:            {http.StatusConflict, codeDenied},
	}}
}

type envelope struct {
	Errors []body `json:"errors"`
}

type body struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError writes one error in the errors list of the specification.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	wire.NoteError(w, code, msg)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(envelope{Errors: []body{{Code: code, Message: msg}}})
}

// WriteCErr writes err as errs answers it.
func WriteCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteError(w, e.Status, e.Code, cerrors.Message(err))
}
