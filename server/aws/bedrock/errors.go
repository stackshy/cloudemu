package bedrock

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const excConflict = "ConflictException"

// errorBody is the JSON body shape Bedrock returns for failures. The SDK reads
// the X-Amzn-ErrorType header to map to a typed exception and falls back to
// the body's type field if absent.
type errorBody struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// errorTable holds the Bedrock exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/bedrock/latest/APIReference/API_CreateGuardrail.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: excConflict},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: excConflict},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "ServiceQuotaExceededException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: excConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusConflict: {excConflict},
	})}).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: "ValidationException"},
	}})
}

// writeErr writes err as Bedrock answers it.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Type: e.Type, Message: msg})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}
