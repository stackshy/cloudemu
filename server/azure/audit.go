package azure

import (
	"net"
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/server"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// defaultActivityCaller is the caller recorded when a request carries no
// identity the emulator can attribute (auth is accepted but not verified).
const defaultActivityCaller = "cloudemu@localhost"

// activityLog records the control-plane writes, deletes and actions ARM took
// on, and how each ended, so the Activity Log API shows real API activity. A
// nil recorder (a monitoring backend without an Activity Log) records nothing.
type activityLog struct{ rec mondriver.ActivityLogRecorder }

func newActivityLog(rec mondriver.ActivityLogRecorder) activityLog { return activityLog{rec: rec} }

// Records implements server.AuditSink: ARM logs a write that it refused for a
// missing group, an unregistered provider or a lock, and none that failed
// authentication.
func (a activityLog) Records(s server.Stage) bool {
	if a.rec == nil {
		return false
	}

	return s == server.StageHandler || s == server.StageContainers || s == server.StageLocks
}

// Begin implements server.AuditSink. An operation a handler runs has a Started
// event and one for its end, with the same correlation id. One that was
// refused before has the Failed event alone.
func (a activityLog) Begin(r *http.Request, c *server.Call) func(server.Result) {
	target, ok := parseTarget(r.Method, r.URL.Path)
	if !ok || target.Types == "" || verbOf(c.Operation) == verbRead {
		return func(server.Result) {}
	}

	ev := activityEvent(r, c, &target)

	if c.Stage == server.StageHandler {
		started := *ev
		started.Status, started.Level = mondriver.ActivityStarted, mondriver.ActivityInformational

		a.rec.RecordActivityLogEvent(&started)

		// The recorder gives an operation without a correlation id its own.
		ev.CorrelationID = started.CorrelationID
	}

	return func(res server.Result) {
		ev.Status, ev.Level = mondriver.ActivitySucceeded, mondriver.ActivityInformational
		if res.Status >= http.StatusBadRequest {
			ev.Status, ev.Level = mondriver.ActivityFailed, mondriver.ActivityError
		}

		a.rec.RecordActivityLogEvent(ev)
	}
}

// activityEvent is the event of a request, without its outcome.
func activityEvent(r *http.Request, c *server.Call, t *armTarget) *mondriver.ActivityLogEvent {
	caller := c.Caller.Display
	if caller == "" {
		caller = defaultActivityCaller
	}

	address, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		address = r.RemoteAddr
	}

	depth, _ := strconv.Atoi(r.Header.Get(recursionguard.DepthHeader))

	return &mondriver.ActivityLogEvent{
		OperationName:    c.Operation,
		ResourceID:       t.ResourceID,
		ResourceProvider: t.Provider,
		ResourceGroup:    t.ResourceGroup,
		SubscriptionID:   t.Subscription,
		Caller:           caller,
		CorrelationID:    r.Header.Get("X-Ms-Correlation-Request-Id"),
		HTTPRequest: mondriver.ActivityHTTPRequest{
			ClientRequestID: r.Header.Get("X-Ms-Client-Request-Id"),
			ClientIPAddress: address,
			Method:          r.Method,
			URI:             r.URL.String(),
		},
		DeliveryDepth: max(depth, 0),
	}
}
