package aws

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
)

// requestRecorder is a handler whose service keeps metrics of the requests it
// got, refused ones included.
type requestRecorder interface {
	RecordRequest(r *http.Request, res *server.Result)
}

// resultSink tells the services that watch the API how each request ended:
// CloudTrail, and the service the request was for.
type resultSink struct{ events eventLog }

// Records implements server.AuditSink. A request that failed authentication
// has no event, but counts in the metrics of its service.
func (resultSink) Records(stage server.Stage) bool {
	return stage == server.StageAuthenticate || stage == server.StageAuthorize || stage == server.StageHandler
}

// Begin implements server.AuditSink.
func (s resultSink) Begin(r *http.Request, c *server.Call) func(server.Result) {
	record := func(server.Result) {}
	if s.events.records(c.Stage) {
		record = s.events.begin(r, c)
	}

	return func(res server.Result) {
		record(res)

		if rr, ok := c.Handler.(requestRecorder); ok {
			rr.RecordRequest(r, &res)
		}
	}
}

// eventLog records a CloudTrail management event for every request a handler
// served or IAM denied, with the error it answered, so LookupEvents reflects
// real API activity. The event goes to the CloudTrail of the region that served
// the request; a region without one records nothing.
type eventLog struct{ regions *RegionSet }

func newEventLog(regions *RegionSet) eventLog { return eventLog{regions: regions} }

// records reports whether a request that ended at stage s has an event:
// CloudTrail has none for one that failed authentication or that no service
// claims.
func (eventLog) records(s server.Stage) bool {
	return s == server.StageHandler || s == server.StageAuthorize
}

// begin returns the function that records the event. The event is named once
// the handler has run, because it reads the form the handler parsed. The caller
// is looked up before, since the call may delete its own key.
func (l eventLog) begin(r *http.Request, c *server.Call) func(server.Result) {
	entry := l.regions.entryOf(r.Context())

	rec := entry.events
	if rec == nil {
		return func(server.Result) {}
	}

	caller := entry.identities.Resolve(r)

	return func(res server.Result) {
		ev, ok := managementEvent(c.Handler, r)
		if !ok {
			return
		}

		ev.CallerARN, ev.CallerID = caller.ARN, caller.UserID

		if res.Status >= http.StatusBadRequest {
			ev.ErrorCode, ev.ErrorMessage = eventError(&res)
		}

		rec.RecordEvent(ev)
	}
}

// eventError is the error of a failed call. A response that carries none,
// such as the answer to a HEAD, is named by its status.
func eventError(res *server.Result) (code, message string) {
	if res.ErrorCode != "" {
		return res.ErrorCode, res.ErrorMessage
	}

	text := http.StatusText(res.Status)

	return strings.ReplaceAll(text, " ", ""), text
}
