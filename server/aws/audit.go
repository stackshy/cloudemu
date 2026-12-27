package aws

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
)

// eventLog records a CloudTrail management event for every served request, so
// LookupEvents reflects real API activity. The event goes to the CloudTrail of
// the region that served the request; a region without one records nothing.
type eventLog struct{ regions *RegionSet }

func newEventLog(regions *RegionSet) eventLog { return eventLog{regions: regions} }

// Records implements server.AuditSink.
func (eventLog) Records(s server.Stage) bool { return s == server.StageHandler }

// Begin implements server.AuditSink. The event is named once the handler has
// run, because it reads the form the handler parsed.
func (l eventLog) Begin(r *http.Request, c *server.Call) func(server.Result) {
	rec := l.regions.entryOf(r.Context()).events
	if rec == nil {
		return func(server.Result) {}
	}

	return func(server.Result) {
		if ev, ok := managementEvent(c.Handler, r); ok {
			rec.RecordEvent(ev)
		}
	}
}
