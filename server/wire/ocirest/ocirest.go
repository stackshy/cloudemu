// Package ocirest provides shared HTTP wire helpers for OCI service handlers:
// JSON encoding, OCI's error shape, opc-* headers, and pagination.
package ocirest

import (
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// OCI request/response headers.
const (
	HeaderRequestID     = "opc-request-id"
	HeaderNextPage      = "opc-next-page"
	HeaderWorkRequestID = "opc-work-request-id"
	HeaderRetryToken    = "opc-retry-token" //nolint:gosec // header name, not a credential
)

// Page size bounds. Real OCI caps a page at 1000 regardless of what the
// caller asks for.
const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// ErrorBody is OCI's error response shape.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteJSON writes a JSON response with the given status code, stamping the
// opc-request-id.
func WriteJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	setRequestID(w, r)
	w.WriteHeader(status)

	if v == nil {
		return
	}

	json.NewEncoder(w).Encode(v) //nolint:errcheck // best-effort response
}

// writeError writes the answer e.
func writeError(w http.ResponseWriter, r *http.Request, e Entry, message string) {
	wire.NoteError(w, e.Code, message)
	w.Header().Set("Content-Type", "application/json")
	setRequestID(w, r)
	w.WriteHeader(e.Status)

	json.NewEncoder(w).Encode(ErrorBody{ //nolint:errcheck // best-effort response
		Code:    e.Code,
		Message: message,
	})
}

// Entry is how OCI answers one error: the HTTP status and the error code.
type Entry struct {
	Status int
	Code   string
}

// OCI codes that answer more than one error.
const (
	codeInvalidParameter        = "InvalidParameter"
	codeNotAuthenticated        = "NotAuthenticated"
	codeNotAuthorizedOrNotFound = "NotAuthorizedOrNotFound"
	codeTooManyRequests         = "TooManyRequests"
)

// Reasons of a request OCI refuses with an answer of its own.
const (
	ReasonIfMatchFailed    = "IfMatchFailed"
	ReasonInvalidRange     = "InvalidRange"
	ReasonMethodNotAllowed = "MethodNotAllowed"
	// ReasonNotAuthenticated is a signed URL that does not grant the call, a 403.
	ReasonNotAuthenticated = "URLNotAuthenticated"
	// ReasonNotFound is a path with nothing behind it.
	ReasonNotFound = "NotFound"
	ReasonTooLarge = "RequestTooLarge"
)

// Errors holds the OCI answer of every cerrors code.
// https://docs.oracle.com/en-us/iaas/Content/API/References/apierrors.htm
//
// NotFound and PermissionDenied both yield 404 NotAuthorizedOrNotFound: OCI
// does not distinguish them, so a caller cannot probe for a resource's
// existence across a compartment boundary.
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, codeNotAuthorizedOrNotFound},
		cerrors.AlreadyExists:      {http.StatusConflict, "Conflict"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, codeInvalidParameter},
		cerrors.FailedPrecondition: {http.StatusConflict, "IncorrectState"},
		cerrors.PermissionDenied:   {http.StatusNotFound, codeNotAuthorizedOrNotFound},
		cerrors.Throttled:          {http.StatusTooManyRequests, codeTooManyRequests},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalServerError"},
		cerrors.Unimplemented:      {http.StatusNotImplemented, "NotImplemented"},
		cerrors.ResourceExhausted:  {http.StatusTooManyRequests, codeTooManyRequests},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, "ServiceUnavailable"},
		cerrors.Unauthenticated:    {http.StatusUnauthorized, codeNotAuthenticated},
		cerrors.Aborted:            {http.StatusPreconditionFailed, "NoEtagMatch"},
	}, Reasons: map[string]Entry{
		ReasonMethodNotAllowed: {http.StatusMethodNotAllowed, ReasonMethodNotAllowed},
		ReasonNotFound:         {http.StatusNotFound, ReasonNotFound},
		ReasonNotAuthenticated: {http.StatusForbidden, codeNotAuthenticated},
		ReasonIfMatchFailed:    {http.StatusPreconditionFailed, ReasonIfMatchFailed},
		ReasonInvalidRange:     {http.StatusRequestedRangeNotSatisfiable, ReasonInvalidRange},
		ReasonTooLarge:         {http.StatusRequestEntityTooLarge, codeInvalidParameter},
	}}
}

// WriteDriverError maps a driver error onto OCI's status and error code.
func WriteDriverError(w http.ResponseWriter, r *http.Request, err error) {
	WriteDriverErrorFrom(w, r, Errors(), err)
}

// WriteDriverErrorFrom maps a driver error as errs answers it: the shared
// answers with the service's own ones.
func WriteDriverErrorFrom(w http.ResponseWriter, r *http.Request, errs wire.Table[Entry], err error) {
	writeError(w, r, errs.Resolve(err), cerrors.Message(err))
}

// DecodeJSON reads a JSON request body into v, writing an error response and
// returning false if it cannot be decoded.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))
		return false
	}

	return true
}

// CompartmentID returns the compartmentId query parameter, which OCI requires
// on nearly every list call.
func CompartmentID(r *http.Request) string {
	return r.URL.Query().Get("compartmentId")
}

// RequireCompartmentID returns the compartmentId query parameter, writing
// OCI's error response and returning false when it is absent.
func RequireCompartmentID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := CompartmentID(r)
	if id == "" {
		WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "compartmentId is required"))
		return "", false
	}

	return id, true
}

// Limit returns the limit query parameter, falling back to DefaultLimit when
// it is absent or unparseable and capping at MaxLimit.
func Limit(r *http.Request) int {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return DefaultLimit
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return DefaultLimit
	}

	return min(n, MaxLimit)
}

// Page returns the page query parameter, OCI's opaque pagination cursor.
func Page(r *http.Request) string {
	return r.URL.Query().Get("page")
}

// SetNextPage stamps the cursor a client passes back as page. An empty token
// sets no header, which is how OCI signals the last page.
func SetNextPage(w http.ResponseWriter, token string) {
	if token != "" {
		w.Header().Set(HeaderNextPage, token)
	}
}

// SetWorkRequestID stamps the work request a client polls for completion.
func SetWorkRequestID(w http.ResponseWriter, id string) {
	w.Header().Set(HeaderWorkRequestID, id)
}

// setRequestID echoes the caller's opc-request-id, which SDKs and logs
// correlate on, and mints one when the caller sent none.
func setRequestID(w http.ResponseWriter, r *http.Request) {
	if w.Header().Get(HeaderRequestID) != "" {
		return
	}

	if r != nil {
		if id := r.Header.Get(HeaderRequestID); id != "" {
			w.Header().Set(HeaderRequestID, id)
			return
		}
	}

	w.Header().Set(HeaderRequestID, idgen.GenerateID("cloudemu"))
}

// PageOffset reads the page cursor of a listing that is cut by offset: the
// offset the next page starts at, or 0 without one. A cursor the listing never
// issued is a 400 ending in foreign, not a silent restart from page one, which
// would loop a paginating client forever.
func PageOffset(w http.ResponseWriter, r *http.Request, foreign string) (int, bool) {
	token := Page(r)
	if token == "" {
		return 0, true
	}

	n, err := strconv.Atoi(token)
	if err != nil || n < 0 {
		WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "page "+strconv.Quote(token)+" "+foreign))

		return 0, false
	}

	return n, true
}

// Paginate cuts one page out of a full listing by OCI's limit and page
// parameters and stamps opc-next-page when more remain. See PageOffset for
// foreign.
func Paginate[T any](w http.ResponseWriter, r *http.Request, items []T, foreign string) ([]T, bool) {
	start, ok := PageOffset(w, r, foreign)
	if !ok {
		return nil, false
	}

	// items[:0] rather than nil: an empty page is [] on the wire, not null.
	if start >= len(items) {
		return items[:0], true
	}

	end := min(start+Limit(r), len(items))
	if end < len(items) {
		SetNextPage(w, strconv.Itoa(end))
	}

	return items[start:end], true
}
