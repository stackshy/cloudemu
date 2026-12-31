package grafana

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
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

// errorTable holds the Grafana exceptions, by code and by name.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors()).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: driver.ExValidation},
	}})
}

// writeErr writes err as errorTable answers it: by the exception name in its
// reason, else by its code.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, bodyOf(e.Type, msg, err))
}

// writeValidation writes a ValidationException with the members of body.
func writeValidation(w http.ResponseWriter, body *errorBody) {
	awsjson.WriteRESTError(w, errorTable().Reasons[driver.ExValidation], body.Message, body)
}

// bodyOf fills the members the API model gives the exception errType.
func bodyOf(errType, msg string, err error) *errorBody {
	detail, _ := cerrors.DetailOf[driver.ErrorDetail](err)
	body := &errorBody{Message: msg, ResourceID: detail.ResourceID, ResourceType: detail.ResourceType}

	switch {
	case cerrors.ReasonOf(err) == driver.ExQuotaExceeded:
		body.ServiceCode = serviceCode
	case errType == driver.ExValidation:
		body.Reason = reasonOther
		if detail.Field != "" {
			body.Reason = reasonFieldValidation
			body.FieldList = []errorField{{Name: detail.Field, Message: msg}}
		}
	}

	return body
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.New(cerrors.NotFound, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// decodeBody unmarshals the request body into v. An empty body is accepted (e.g.
// an update with no fields) and leaves v at its zero value.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}

		writeValidation(w, &errorBody{Message: "invalid JSON: " + err.Error(), Reason: reasonCannotParse})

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
