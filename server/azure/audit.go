package azure

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// defaultActivityCaller is the caller recorded when a request carries no
// identity the emulator can attribute (auth is accepted but not verified).
const defaultActivityCaller = "cloudemu@localhost"

// activityLog records the control-plane writes, deletes and actions a handler
// served, so the Activity Log API shows real API activity. A nil recorder (a
// monitoring backend without an Activity Log) records nothing.
type activityLog struct{ rec mondriver.ActivityLogRecorder }

func newActivityLog(rec mondriver.ActivityLogRecorder) activityLog { return activityLog{rec: rec} }

// Records implements server.AuditSink.
func (a activityLog) Records(s server.Stage) bool { return a.rec != nil && s == server.StageHandler }

// Begin implements server.AuditSink.
func (a activityLog) Begin(r *http.Request, c *server.Call) func(server.Result) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok || !isAdministrative(c.Operation, &rp) {
		return func(server.Result) {}
	}

	ev := &mondriver.ActivityLogEvent{
		OperationName:    c.Operation,
		ResourceID:       strings.TrimRight(r.URL.Path, "/"),
		ResourceProvider: rp.Provider,
		ResourceGroup:    rp.ResourceGroup,
		SubscriptionID:   rp.Subscription,
		Caller:           defaultActivityCaller,
	}

	return func(server.Result) { a.rec.RecordActivityLogEvent(ev) }
}
