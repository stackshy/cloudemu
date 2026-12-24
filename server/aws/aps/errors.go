package aps

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// serviceCode is the APS service code on quota and throttling exceptions.
const serviceCode = "aps"

const fieldClientToken = "clientToken"

var clientTokenPattern = regexp.MustCompile(`^[\x21-\x7e]{1,64}$`)

// ValidationException reasons.
const (
	reasonFieldValidation  = "FIELD_VALIDATION_FAILED"
	reasonCannotParse      = "CANNOT_PARSE"
	reasonUnknownOperation = "UNKNOWN_OPERATION"
	reasonOther            = "OTHER"
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception, and the members that exception has.
type errorBody struct {
	Message      string            `json:"message"`
	ResourceID   string            `json:"resourceId,omitempty"`
	ResourceType string            `json:"resourceType,omitempty"`
	ServiceCode  string            `json:"serviceCode,omitempty"`
	QuotaCode    string            `json:"quotaCode,omitempty"`
	Reason       string            `json:"reason,omitempty"`
	FieldList    []validationField `json:"fieldList,omitempty"`
}

type validationField struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType string, body *errorBody) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(body)
}

func writeValidation(w http.ResponseWriter, status int, reason, msg string) {
	writeError(w, status, driver.ExValidation, &errorBody{Message: msg, Reason: reason})
}

// statusForException returns the HTTP status for an APS exception name.
func statusForException(exception string) int {
	switch exception {
	case driver.ExResourceNotFound:
		return http.StatusNotFound
	case driver.ExValidation:
		return http.StatusBadRequest
	case driver.ExConflict:
		return http.StatusConflict
	case driver.ExServiceQuotaExceeded:
		return http.StatusPaymentRequired
	case driver.ExAccessDenied:
		return http.StatusForbidden
	case driver.ExThrottling:
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}

// exceptionForCode maps a canonical cloudemu code to an APS exception name for
// errors that did not carry an explicit driver.APIError tag, such as injected
// faults.
func exceptionForCode(err error) string {
	switch cerrors.GetCode(err) {
	case cerrors.NotFound:
		return driver.ExResourceNotFound
	case cerrors.AlreadyExists, cerrors.FailedPrecondition:
		return driver.ExConflict
	case cerrors.InvalidArgument:
		return driver.ExValidation
	case cerrors.PermissionDenied:
		return driver.ExAccessDenied
	case cerrors.Throttled:
		return driver.ExThrottling
	case cerrors.ResourceExhausted:
		return driver.ExServiceQuotaExceeded
	case cerrors.OK, cerrors.Internal, cerrors.Unimplemented, cerrors.Unavailable:
		return driver.ExInternalServer
	}

	return driver.ExInternalServer
}

// writeErr maps a driver error to the precise APS exception. Tagged
// driver.APIError values are honored first so the exact exception name and its
// members are preserved; untagged errors fall back to the canonical-code
// mapping.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *driver.APIError
	if !errors.As(err, &apiErr) {
		apiErr = &driver.APIError{Exception: exceptionForCode(err)}
	}

	body := &errorBody{
		Message:      cerrors.Message(err),
		ResourceID:   apiErr.ResourceID,
		ResourceType: apiErr.ResourceType,
	}

	switch apiErr.Exception {
	case driver.ExValidation:
		body.Reason = reasonOther
		if apiErr.Field != "" {
			body.Reason = reasonFieldValidation
			body.FieldList = []validationField{{Name: apiErr.Field, Message: body.Message}}
		}
	case driver.ExServiceQuotaExceeded, driver.ExThrottling:
		body.ServiceCode = serviceCode
		body.QuotaCode = apiErr.QuotaCode
	}

	writeError(w, statusForException(apiErr.Exception), apiErr.Exception, body)
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeError(w, http.StatusNotFound, driver.ExResourceNotFound, &errorBody{Message: "unsupported path: " + path})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeValidation(w, http.StatusMethodNotAllowed, reasonUnknownOperation, "method not allowed")
}

// decodeBody reads the request body into v, writing a ValidationException if it
// is not JSON of that shape or its clientToken is malformed. An empty body leaves v as it is (e.g. a create with
// no fields).
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var (
		raw   json.RawMessage
		token struct {
			ClientToken *string `json:"clientToken"`
		}
	)

	err := json.NewDecoder(r.Body).Decode(&raw)
	if errors.Is(err, io.EOF) {
		return true
	}

	if err == nil {
		err = errors.Join(json.Unmarshal(raw, v), json.Unmarshal(raw, &token))
	}

	if err != nil {
		writeValidation(w, http.StatusBadRequest, reasonCannotParse, "invalid JSON: "+err.Error())

		return false
	}

	return token.ClientToken == nil || checkClientToken(w, *token.ClientToken)
}

// checkClientToken checks a client token that is present in a request, writing a
// ValidationException if it is not 1-64 printable ASCII characters.
func checkClientToken(w http.ResponseWriter, token string) bool {
	if clientTokenPattern.MatchString(token) {
		return true
	}

	writeErr(w, &driver.APIError{
		Exception: driver.ExValidation,
		Err:       cerrors.New(cerrors.InvalidArgument, "clientToken must be 1 to 64 characters long and match the pattern [!-~]+"),
		Field:     fieldClientToken,
	})

	return false
}

// decodeBodyMap reads the request body into a map of raw fields.
func decodeBodyMap(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	out := map[string]json.RawMessage{}

	ok := decodeBody(w, r, &out)

	return out, ok
}

// writeJSON writes a restJson1 success body.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(v)
}
