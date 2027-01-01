package gcprest

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/computeop"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// WithComputeChange returns r with the change it asks for in its context, so
// the provider can describe the operation the change starts. rp is the parsed
// path of r. A GET asks for no change.
func WithComputeChange(r *http.Request, rp *ResourcePath) *http.Request {
	if r.Method == http.MethodGet {
		return r
	}

	c := computeop.Change{
		Project: rp.Project, Scope: rp.Scope, Collection: rp.ResourceType, Name: rp.ResourceName, Type: ComputeVerb(r.Method, rp.Action),
		RequestID: r.URL.Query().Get("requestId"),
	}
	if rp.ScopeName != "" {
		c.Scope += "/" + rp.ScopeName
	}

	return r.WithContext(computeop.WithRequest(r.Context(), c))
}

// ComputeVerb is the operationType of a change: the custom verb of its URL, or
// the API method its HTTP method stands for.
func ComputeVerb(method, action string) string {
	switch {
	case action != "":
		return action
	case method == http.MethodPost:
		return "insert"
	case method == http.MethodPut:
		return "update"
	case method == http.MethodPatch:
		return "patch"
	default:
		return "delete"
	}
}

// WriteComputeOperation answers r with the operation the provider recorded for
// it. A driver without an operation registry records none: the reply then says
// the change is done, and there is nothing to poll.
func WriteComputeOperation(w http.ResponseWriter, r *http.Request, host string) {
	op, ok := opdriver.SlotFrom(r.Context()).Operation()
	if !ok {
		op = opdriver.Operation{Progress: 100}

		if c, found := computeop.Request(r.Context()); found {
			op.Parent, op.Type, op.Target, op.RequestID = c.Parent(), c.Type, c.Target(), c.RequestID
		}
	}

	WriteJSON(w, http.StatusOK, ComputeOperation(&op, host))
}
