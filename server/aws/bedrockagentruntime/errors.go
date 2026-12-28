package bedrockagentruntime

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/bedrockagentruntime/driver"
)

// errorBody is the JSON body shape the runtime returns for failures. The SDK
// reads the X-Amzn-ErrorType header to map to a typed exception and falls back
// to the body's type field if absent.
type errorBody struct {
	Type         string `json:"__type"`
	Message      string `json:"message"`
	ResourceName string `json:"resourceName,omitempty"`
}

// errorTable holds the Bedrock agent runtime exceptions that differ from the shared ones.
// A failed call to a foundation model, knowledge base or action is Unavailable.
// https://docs.aws.amazon.com/bedrock/latest/APIReference/API_agent-runtime_InvokeAgent.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: "ServiceQuotaExceededException"},
		cerrors.Unavailable:       {Status: http.StatusFailedDependency, Type: "DependencyFailedException"},
	}, Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: "ValidationException"},
	}})
}

// writeErr writes err as the Bedrock agent runtime answers it. The dependency
// that failed is named in the body when the provider knows it.
func writeErr(w http.ResponseWriter, err error) {
	var (
		re       *driver.ResourceError
		resource string
	)

	if errors.As(err, &re) {
		resource = re.ResourceName
	}

	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Type: e.Type, Message: msg, ResourceName: resource})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}
