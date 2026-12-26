package codeartifact

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception; resourceId, resourceType and reason fill
// the matching members of ResourceNotFound, Conflict, ServiceQuotaExceeded and
// Validation exceptions.
type errorBody struct {
	Message      string `json:"message"`
	ResourceID   string `json:"resourceId,omitempty"`
	ResourceType string `json:"resourceType,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType string, body errorBody) {
	awsjson.WriteRESTError(w, status, errType, body.Message, body)
}

// WriteAccessDenied writes the authorization 403 in the restJson1 shape, so an
// --enforce-auth denial looks like every other CodeArtifact error.
func (*Handler) WriteAccessDenied(w http.ResponseWriter, _ *http.Request, msg string) {
	writeError(w, http.StatusForbidden, "AccessDeniedException", errorBody{Message: msg})
}

// writeErr writes err as CodeArtifact answers it: a tagged driver.APIError
// names its exception and the resource.
func writeErr(w http.ResponseWriter, err error) {
	body := errorBody{Message: cerrors.Message(err)}

	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		body.ResourceID, body.ResourceType, body.Reason = apiErr.ResourceID, apiErr.ResourceType, apiErr.Reason
		err = wire.WithReason(err, apiErr.Exception)
	}

	e := awsjson.ByType(awsjson.RESTErrors()).Resolve(err)
	writeError(w, e.Status, e.Type, body)
}

// writeErrNoNotFound is writeErr for an operation the API does not model
// ResourceNotFoundException for: a missing resource is reported as a
// ValidationException instead, the only 4xx such an operation can return.
func writeErrNoNotFound(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		writeValidation(w, cerrors.Message(err))

		return
	}

	writeErr(w, err)
}

func writeValidation(w http.ResponseWriter, msg string) {
	writeError(w, http.StatusBadRequest, driver.ExValidation, errorBody{Message: msg, Reason: driver.ReasonFieldValidationFailed})
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeError(w, http.StatusNotFound, driver.ExNotFound, errorBody{Message: "unsupported path: " + path})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeValidation(w, "method not allowed")
}

// decodeBody reads the request body as JSON into v. An empty body leaves v
// untouched.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeValidation(w, "invalid JSON: "+err.Error())

		return false
	}

	return true
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}
