package bedrockagent

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// errorBody is the JSON body shape Bedrock Agent returns for failures. The SDK
// reads the X-Amzn-ErrorType header to map to a typed exception and falls back
// to the body's __type field if absent.
type errorBody struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	awsjson.WriteRESTError(w, status, errType, msg, errorBody{Type: errType, Message: msg})
}

// writeErr writes err as Agents for Bedrock answers it.
func writeErr(w http.ResponseWriter, err error) {
	e := awsjson.RESTErrors().Resolve(err)
	writeError(w, e.Status, e.Type, cerrors.Message(err))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "ValidationException", "method not allowed")
}

func notFound(w http.ResponseWriter, p string) {
	writeError(w, http.StatusNotFound, "ResourceNotFoundException", "unsupported path: "+p)
}
