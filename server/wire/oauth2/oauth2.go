// Package oauth2 writes the errors of an OAuth 2.0 token endpoint (RFC 6749
// section 5.2), whichever cloud serves it.
package oauth2

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The error codes of RFC 6749 the token endpoints answer with. Each is also the
// reason of a cloudemu error that answers with it.
const (
	InvalidRequest       = "invalid_request"
	InvalidGrant         = "invalid_grant"
	InvalidScope         = "invalid_scope"
	InvalidClient        = "invalid_client"
	UnauthorizedClient   = "unauthorized_client"
	UnsupportedGrantType = "unsupported_grant_type"
	ServerError          = "server_error"

	temporarilyUnavailable = "temporarily_unavailable"
	accessDenied           = "access_denied"
)

// Entry is how a token endpoint answers one error.
type Entry struct {
	Status int
	Error  string
}

// Errors holds the answer of every cerrors code and of the reasons above. The
// RFC gives every error of the request a 400 and lets a 401 say that the client
// did not authenticate; Google and Red Hat SSO answer unauthorized_client with
// a 401 too.
func Errors() wire.Table[Entry] {
	badRequest := Entry{http.StatusBadRequest, InvalidRequest}

	return wire.Table[Entry]{
		Codes: map[cerrors.Code]Entry{
			cerrors.NotFound:           {http.StatusBadRequest, InvalidGrant},
			cerrors.AlreadyExists:      badRequest,
			cerrors.InvalidArgument:    badRequest,
			cerrors.FailedPrecondition: {http.StatusBadRequest, InvalidGrant},
			cerrors.PermissionDenied:   {http.StatusForbidden, accessDenied},
			cerrors.Throttled:          {http.StatusTooManyRequests, temporarilyUnavailable},
			cerrors.Internal:           {http.StatusInternalServerError, ServerError},
			cerrors.Unimplemented:      {http.StatusBadRequest, UnsupportedGrantType},
			cerrors.ResourceExhausted:  {http.StatusTooManyRequests, temporarilyUnavailable},
			cerrors.Unavailable:        {http.StatusServiceUnavailable, temporarilyUnavailable},
			cerrors.Unauthenticated:    {http.StatusUnauthorized, InvalidClient},
			cerrors.Aborted:            badRequest,
		},
		Reasons: map[string]Entry{
			InvalidRequest:       badRequest,
			InvalidGrant:         {http.StatusBadRequest, InvalidGrant},
			InvalidScope:         {http.StatusBadRequest, InvalidScope},
			InvalidClient:        {http.StatusUnauthorized, InvalidClient},
			UnauthorizedClient:   {http.StatusUnauthorized, UnauthorizedClient},
			UnsupportedGrantType: {http.StatusBadRequest, UnsupportedGrantType},
			ServerError:          {http.StatusInternalServerError, ServerError},
		},
	}
}

type errorBody struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

// WriteError answers with the RFC 6749 code name, the way Errors resolves it.
func WriteError(w http.ResponseWriter, name, description string) {
	writeEntry(w, Errors().Reasons[name], description)
}

// WriteCErr writes the answer Errors holds for err.
func WriteCErr(w http.ResponseWriter, err error) {
	writeEntry(w, Errors().Resolve(err), cerrors.Message(err))
}

func writeEntry(w http.ResponseWriter, e Entry, description string) {
	wire.NoteError(w, e.Error, description)

	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	w.WriteHeader(e.Status)

	_ = json.NewEncoder(w).Encode(errorBody{Error: e.Error, Description: description})
}

// Codec writes the errors of a token endpoint route.
type Codec struct{}

// WriteError implements server.Codec.
func (Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) { WriteCErr(w, err) }

// WriteNotImplemented answers a token endpoint cloudemu does not have.
func (Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	WriteCErr(w, wire.NotImplementedError(r))
}
