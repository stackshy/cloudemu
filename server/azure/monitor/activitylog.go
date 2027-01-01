package monitor

import (
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// activityLogSuffix is the Activity Log "list management events" API path
// (GET {scope}/providers/Microsoft.Insights/eventtypes/management/values).
const activityLogSuffix = "/providers/microsoft.insights/eventtypes/management/values"

// ActivityLogHandler serves the Azure Activity Log read API. It surfaces the
// management events the wire server auto-records as ARM operations flow through
// it (see the server observer), so a client that lists the Activity Log sees
// real API activity. It is backed by the optional ActivityLogRecorder
// capability; when the monitoring backend doesn't implement it, the route is
// false so the handler adds nothing.
type ActivityLogHandler struct {
	rec mondriver.ActivityLogRecorder
}

// NewActivityLogHandler returns an Activity Log handler when m implements the
// recorder capability, else nil (so callers register it only when usable).
func NewActivityLogHandler(m mondriver.Monitoring) *ActivityLogHandler {
	rec, ok := m.(mondriver.ActivityLogRecorder)
	if !ok {
		return nil
	}

	return &ActivityLogHandler{rec: rec}
}

// claims accepts GETs on {scope}/providers/Microsoft.Insights/eventtypes/
// management/values. The lowercased-suffix match wins over any resource handler.
func (h *ActivityLogHandler) claims(r *http.Request) bool {
	if h == nil || h.rec == nil || r.Method != http.MethodGet {
		return false
	}

	return strings.HasSuffix(strings.ToLower(r.URL.Path), activityLogSuffix)
}

// Routes declares the ARM resource types the handler serves.
func (h *ActivityLogHandler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, "eventtypes")
}

func (h *ActivityLogHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := mondriver.ActivityLogQuery{
		ResourceGroup: filterEq(r.URL.Query().Get("$filter"), "resourceGroupName"),
		StartTime:     filterTime(r.URL.Query().Get("$filter"), "ge"),
		EndTime:       filterTime(r.URL.Query().Get("$filter"), "le"),
	}

	events, err := h.rec.ListActivityLogEvents(r.Context(), q)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	value := make([]map[string]any, 0, len(events))
	for i := range events {
		value = append(value, activityLogJSON(&events[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

// localizedText is a value of the API with its display text.
type localizedText struct {
	Value          string `json:"value"`
	LocalizedValue string `json:"localizedValue"`
}

// activityLogJSON renders one event in the shape the Activity Log API returns.
func activityLogJSON(e *mondriver.ActivityLogEvent) map[string]any {
	eventName := localizedText{Value: "EndRequest", LocalizedValue: "End request"}
	if e.Status == mondriver.ActivityStarted {
		eventName = localizedText{Value: "BeginRequest", LocalizedValue: "Begin request"}
	}

	return map[string]any{
		"eventDataId":       e.EventID,
		"correlationId":     e.CorrelationID,
		"eventName":         eventName,
		"operationName":     localizable(e.OperationName),
		"status":            localizable(e.Status),
		"level":             e.Level,
		"resourceId":        e.ResourceID,
		"resourceGroupName": e.ResourceGroup,

		"resourceProviderName": localizable(e.ResourceProvider),
		"subscriptionId":       e.SubscriptionID,
		"caller":               e.Caller,
		"eventTimestamp":       e.EventTimestamp.UTC().Format(time.RFC3339Nano),
		"httpRequest": map[string]any{
			"clientRequestId": e.HTTPRequest.ClientRequestID, "clientIpAddress": e.HTTPRequest.ClientIPAddress,
			"method": e.HTTPRequest.Method, "uri": e.HTTPRequest.URI,
		},
		"category": localizable("Administrative"),
	}
}

// filterEq pulls the value of "<field> eq '<value>'" from an OData $filter, if
// present. Activity Log filters are simple conjunctions, so a substring scan is
// enough for the fields the emulator supports.
func filterEq(filter, field string) string {
	lower := strings.ToLower(filter)
	key := strings.ToLower(field) + " eq '"

	i := strings.Index(lower, key)
	if i < 0 {
		return ""
	}

	rest := filter[i+len(key):]
	if j := strings.IndexByte(rest, '\''); j >= 0 {
		return rest[:j]
	}

	return ""
}

// filterTime pulls the timestamp of "eventTimestamp <op> '<rfc3339>'" from an
// OData $filter, where op is "ge" (start) or "le" (end). A missing or
// unparseable bound returns the zero time (no bound).
func filterTime(filter, op string) time.Time {
	lower := strings.ToLower(filter)
	key := "eventtimestamp " + op + " '"

	i := strings.Index(lower, key)
	if i < 0 {
		return time.Time{}
	}

	rest := filter[i+len(key):]

	j := strings.IndexByte(rest, '\'')
	if j < 0 {
		return time.Time{}
	}

	t, err := time.Parse(time.RFC3339, rest[:j])
	if err != nil {
		return time.Time{}
	}

	return t
}
