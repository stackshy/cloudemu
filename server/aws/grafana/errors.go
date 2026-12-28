package grafana

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// serviceCode is the serviceCode member of a ServiceQuotaExceededException.
const serviceCode = "grafana"

// Values of a ValidationException's reason member.
const (
	reasonCannotParse     = "CANNOT_PARSE"
	reasonFieldValidation = "FIELD_VALIDATION_FAILED"
	reasonOther           = "OTHER"
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception. The members after message belong to
// particular exceptions and are omitted from the others.
type errorBody struct {
	Message      string       `json:"message"`
	Reason       string       `json:"reason,omitempty"`
	FieldList    []errorField `json:"fieldList,omitempty"`
	ResourceID   string       `json:"resourceId,omitempty"`
	ResourceType string       `json:"resourceType,omitempty"`
	ServiceCode  string       `json:"serviceCode,omitempty"`
}

// errorField is a ValidationExceptionField.
type errorField struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	body := errorBody{Message: msg}
	if errType == driver.ExValidation {
		body.Reason = reasonOther
	}

	writeErrorBody(w, status, errType, &body)
}

func writeErrorBody(w http.ResponseWriter, status int, errType string, body *errorBody) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(body)
}

// statusForException returns the HTTP status for a Grafana exception name.
func statusForException(exception string) int {
	switch exception {
	case driver.ExResourceNotFound:
		return http.StatusNotFound
	case driver.ExValidation:
		return http.StatusBadRequest
	case driver.ExConflict:
		return http.StatusConflict
	case driver.ExAccessDenied:
		return http.StatusForbidden
	case driver.ExQuotaExceeded:
		return http.StatusPaymentRequired
	default:
		return http.StatusInternalServerError
	}
}

// writeErr maps a driver error to the precise Grafana exception. Tagged
// driver.APIError values are honored first so the exact exception name is
// preserved; untagged errors resolve through the shared table.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		writeErrorBody(w, statusForException(apiErr.Exception), apiErr.Exception, apiErrorBody(apiErr, msg))

		return
	}

	e := awsjson.RESTErrors().Resolve(err)
	writeError(w, e.Status, e.Type, msg)
}

// apiErrorBody fills the members the API model gives apiErr's exception.
func apiErrorBody(apiErr *driver.APIError, msg string) *errorBody {
	body := &errorBody{Message: msg, ResourceID: apiErr.ResourceID, ResourceType: apiErr.ResourceType}

	switch apiErr.Exception {
	case driver.ExQuotaExceeded:
		body.ServiceCode = serviceCode
	case driver.ExValidation:
		body.Reason = reasonOther
		if apiErr.Field != "" {
			body.Reason = reasonFieldValidation
			body.FieldList = []errorField{{Name: apiErr.Field, Message: msg}}
		}
	}

	return body
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeError(w, http.StatusNotFound, driver.ExResourceNotFound, "unsupported path: "+path)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, driver.ExValidation, "method not allowed")
}

// decodeBody unmarshals the request body into v. An empty body is accepted (e.g.
// an update with no fields) and leaves v at its zero value.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}

		writeErrorBody(w, http.StatusBadRequest, driver.ExValidation,
			&errorBody{Message: "invalid JSON: " + err.Error(), Reason: reasonCannotParse})

		return false
	}

	return true
}

// writeJSON writes a restJson1 success body with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(v)
}
