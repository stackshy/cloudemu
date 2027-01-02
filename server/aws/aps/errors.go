package aps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// serviceCode is the APS service code on quota and throttling exceptions.
const serviceCode = "aps"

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

// errorTable holds the APS exceptions, by code and by name.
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

// bodyOf fills the members the API model gives the exception errType.
func bodyOf(errType, msg string, err error) *errorBody {
	detail, _ := cerrors.DetailOf[driver.ErrorDetail](err)
	body := &errorBody{Message: msg, ResourceID: detail.ResourceID, ResourceType: detail.ResourceType}

	switch errType {
	case driver.ExValidation:
		body.Reason = reasonOther

		switch {
		case cerrors.ReasonOf(err) == awsjson.ReasonMethodNotAllowed:
			body.Reason = reasonUnknownOperation
		case detail.Field != "":
			body.Reason = reasonFieldValidation
			body.FieldList = []validationField{{Name: detail.Field, Message: msg}}
		}
	case driver.ExServiceQuotaExceeded, driver.ExThrottling:
		body.ServiceCode = serviceCode
		body.QuotaCode = detail.QuotaCode
	}

	return body
}

// writeValidation writes a ValidationException for a request that cannot be
// decoded.
func writeValidation(w http.ResponseWriter, body *errorBody) {
	awsjson.WriteRESTError(w, errorTable().Reasons[driver.ExValidation], body.Message, body)
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.New(cerrors.NotFound, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// decodeBody reads the request body into v and returns the context for the
// driver call, which carries the clientToken the body holds. It writes a
// ValidationException if the body is not JSON of that shape. An empty body
// leaves v as it is (e.g. a create with no fields).
func decodeBody(w http.ResponseWriter, r *http.Request, v any) (context.Context, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var (
		raw   json.RawMessage
		token struct {
			ClientToken *string `json:"clientToken"`
		}
	)

	err := json.NewDecoder(r.Body).Decode(&raw)
	if errors.Is(err, io.EOF) {
		return r.Context(), true
	}

	if err == nil {
		err = errors.Join(json.Unmarshal(raw, v), json.Unmarshal(raw, &token))
	}

	if err != nil {
		writeValidation(w, &errorBody{Message: "invalid JSON: " + err.Error(), Reason: reasonCannotParse})

		return nil, false
	}

	if token.ClientToken == nil {
		return r.Context(), true
	}

	return driver.WithClientToken(r.Context(), *token.ClientToken), true
}

// writeJSON writes a restJson1 success body.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(v)
}
