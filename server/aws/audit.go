package aws

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
)

// eventLog records a CloudTrail management event for every request a handler
// served or IAM denied, with the error it answered, so LookupEvents reflects
// real API activity. The event goes to the CloudTrail of the region that served
// the request; a region without one records nothing.
type eventLog struct{ regions *RegionSet }

func newEventLog(regions *RegionSet) eventLog { return eventLog{regions: regions} }

// Records implements server.AuditSink. CloudTrail has no event for a request
// that failed authentication or that no service claims.
func (eventLog) Records(s server.Stage) bool {
	return s == server.StageHandler || s == server.StageAuthorize
}

// Begin implements server.AuditSink. The event is named once the handler has
// run, because it reads the form the handler parsed.
func (l eventLog) Begin(r *http.Request, c *server.Call) func(server.Result) {
	rec := l.regions.entryOf(r.Context()).events
	if rec == nil {
		return func(server.Result) {}
	}

	return func(res server.Result) {
		ev, ok := managementEvent(c.Handler, r)
		if !ok {
			return
		}

		if res.Status >= http.StatusBadRequest {
			ev.ErrorCode, ev.ErrorMessage = eventError(res)
		}

		rec.RecordEvent(ev)
	}
}

// eventError is the error of a failed call. A response that carries none,
// such as the answer to a HEAD, is named by its status.
func eventError(res server.Result) (code, message string) {
	if res.ErrorCode != "" {
		return res.ErrorCode, res.ErrorMessage
	}

	text := http.StatusText(res.Status)

	return strings.ReplaceAll(text, " ", ""), text
}
