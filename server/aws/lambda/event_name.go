package lambda

import "net/http"

// OperationName returns the Lambda API operation of a request for CloudTrail.
// Invoke, function URL invocations and layer downloads are not in management
// event history, so they return "".
func (*Handler) OperationName(r *http.Request) string {
	op, _ := classify(r)

	switch op {
	case opInvoke, opInvokeFunctionURL, opDownloadLayerVersion:
		return ""
	default:
		return op
	}
}
