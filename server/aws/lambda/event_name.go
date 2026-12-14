package lambda

import "net/http"

// OperationName returns the Lambda API operation of a request for CloudTrail.
// Invoke and function URL invocations are data events, which management event
// history does not include, so they return "".
func (*Handler) OperationName(r *http.Request) string {
	op, _ := classify(r)

	switch op {
	case opInvoke, opInvokeFunctionURL:
		return ""
	default:
		return op
	}
}
