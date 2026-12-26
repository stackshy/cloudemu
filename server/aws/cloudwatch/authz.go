package cloudwatch

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
)

// IAMChecks names the IAM action of a request from the operation dispatch
// will run, picked by the same cloudwatchOp ServeHTTP uses for all three
// protocols. A CBOR request with a query-string Action, or a JSON target
// alongside a form Action, is therefore authorized as the operation that
// actually executes. An unknown operation is authorized as such and then
// answered with an error, so nothing runs.
func (h *Handler) IAMChecks(r *http.Request, _ awsauthz.Scope) ([]awsauthz.Check, bool) {
	decodeRequestBody(r)

	op, _, err := cloudwatchOp(r)
	if err != nil || op == "" {
		return nil, false
	}

	return awsauthz.Single(h.IAMService()+":"+op, ""), true
}
