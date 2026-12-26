package aws

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// eventLog records a CloudTrail management event for every served request, so
// LookupEvents reflects real API activity. A nil recorder (no CloudTrail
// backend) records nothing.
type eventLog struct {
	rec cloudtraildriver.EventRecorder
}

func newEventLog(rec cloudtraildriver.EventRecorder) eventLog { return eventLog{rec: rec} }

// Records implements server.AuditSink.
func (l eventLog) Records(s server.Stage) bool { return l.rec != nil && s == server.StageHandler }

// Begin implements server.AuditSink. The event is named once the handler has
// run, because it reads the form the handler parsed.
func (l eventLog) Begin(r *http.Request, c *server.Call) func(server.Result) {
	return func(server.Result) {
		if ev, ok := managementEvent(c.Handler, r); ok {
			l.rec.RecordEvent(ev)
		}
	}
}
