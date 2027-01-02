package monitor

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	metricsSuffix       = "/providers/microsoft.insights/metrics"
	metricDefsSuffix    = "/providers/microsoft.insights/metricdefinitions"
	metricNSSuffix      = "/providers/microsoft.insights/metricnamespaces"
	defaultIntervalPT   = "PT1M"
	intervalFull        = "FULL"
	defaultTimespanHour = time.Hour
)

// MetricsHandler serves the microsoft.insights data plane
// (Microsoft.Insights/metrics, metricDefinitions and metricNamespaces): an
// extension resource hanging off any resource URI. It reads the timeseries the
// compute/storage mocks pushed into the monitoring driver.
type MetricsHandler struct {
	mon    mondriver.Monitoring
	router http.Handler
}

// NewMetricsHandler returns a metrics data-plane handler backed by m.
func NewMetricsHandler(m mondriver.Monitoring) *MetricsHandler {
	return &MetricsHandler{mon: m}
}

// SetRouter installs the ARM router used to read the region of the resource
// the metrics hang off.
func (h *MetricsHandler) SetRouter(router http.Handler) {
	h.router = router
}

// now reads the monitoring backend's clock, so a FakeClock set on the provider
// also drives the default metrics window. A backend without a clock has no
// "now", so its default window is the zero time.
func (h *MetricsHandler) now() time.Time {
	if c, ok := h.mon.(interface{ Clock() config.Clock }); ok {
		return c.Clock().Now().UTC()
	}

	return time.Time{}
}

// claims accepts GETs on {resourceUri}/providers/microsoft.insights/metrics,
// .../metricDefinitions and .../metricNamespaces. The match is on the
// lowercased path suffix, so it wins over the underlying resource's own
// handler regardless of which provider the resource belongs to.
func (*MetricsHandler) claims(r *http.Request) bool {
	p := strings.ToLower(r.URL.Path)

	return strings.HasSuffix(p, metricsSuffix) || strings.HasSuffix(p, metricDefsSuffix) || strings.HasSuffix(p, metricNSSuffix)
}

// Routes declares the ARM resource types the handler serves.
func (h *MetricsHandler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, "metrics", "metricDefinitions", "metricNamespaces")
}

func (h *MetricsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "GET required"))
		return
	}

	p := strings.ToLower(r.URL.Path)

	switch {
	case strings.HasSuffix(p, metricDefsSuffix):
		h.listDefinitions(w, r)
	case strings.HasSuffix(p, metricNSSuffix):
		listNamespaces(w, r)
	default:
		h.listMetrics(w, r)
	}
}

// resourceURI returns the ARM resource id the metrics hang off (the path with
// the trailing /providers/microsoft.insights/<leaf> removed), without its
// leading slash.
func resourceURI(path, suffix string) string {
	idx := strings.Index(strings.ToLower(path), suffix)
	if idx < 0 {
		return strings.TrimPrefix(path, "/")
	}

	return strings.Trim(path[:idx], "/")
}

// namespaceFor derives the metric namespace: the explicit metricnamespace query
// wins, otherwise it is the provider/type of the resource URI (e.g.
// "Microsoft.Compute/virtualMachines"), which is exactly the namespace the
// compute mock stores its datapoints under.
func namespaceFor(r *http.Request, uri string) string {
	if ns := r.URL.Query().Get("metricnamespace"); ns != "" {
		return ns
	}

	return namespaceFromURI(uri)
}

func namespaceFromURI(uri string) string {
	const key = "/providers/"

	i := strings.LastIndex(strings.ToLower(uri), key)
	if i < 0 {
		return ""
	}

	const providerTypePair = 2

	parts := strings.Split(strings.Trim(uri[i+len(key):], "/"), "/")
	if len(parts) < providerTypePair {
		return ""
	}

	return parts[0] + "/" + parts[1]
}

// queryWindow is the parsed timespan and interval of a metrics query.
type queryWindow struct {
	start, end time.Time
	period     int    // seconds
	interval   string // as echoed
}

// bucketStart is where the first bucket starts: start rounded down to the
// interval, as Azure aligns timestamps, except for FULL, which has one bucket.
func (w queryWindow) bucketStart() time.Time {
	if w.interval == intervalFull || w.period <= 0 {
		return w.start
	}

	return w.start.Truncate(time.Duration(w.period) * time.Second)
}

// parseWindow reads timespan ("start/end", "start/duration", "duration/end"
// or "duration", ISO 8601) and interval (ISO 8601 or FULL). The default
// timespan is the last hour and the default interval PT1M, as in Azure.
func parseWindow(q map[string][]string, now time.Time) (queryWindow, bool) {
	win := queryWindow{start: now.Add(-defaultTimespanHour), end: now, interval: defaultIntervalPT}

	if ts := first(q, "timespan"); ts != "" {
		start, end, ok := parseTimespan(ts, now)
		if !ok {
			return win, false
		}

		win.start, win.end = start, end
	}

	if iv := first(q, "interval"); iv != "" {
		win.interval = strings.ToUpper(iv)
	}

	if win.interval == intervalFull {
		win.period = int(win.end.Sub(win.start).Seconds()) + 1

		return win, true
	}

	d, ok := insightsdriver.ParseDuration(win.interval)
	if !ok {
		return win, false
	}

	win.period = int(d.Seconds())

	return win, true
}

// timeLayouts are the timestamp forms a timespan may use. The Azure CLI sends
// local timestamps with no zone, which Azure reads as UTC.
func timeLayouts() []string {
	return []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04", time.DateOnly}
}

func parseTime(s string) (time.Time, error) {
	var err error

	for _, layout := range timeLayouts() {
		var t time.Time
		if t, err = time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}

	return time.Time{}, err
}

func parseTimespan(ts string, now time.Time) (start, end time.Time, ok bool) {
	// The Azure CLI escapes the timespan twice; undo the second layer. A "+"
	// zone offset sent unescaped arrives as a space.
	if strings.Contains(ts, "%") {
		if unescaped, err := url.PathUnescape(ts); err == nil {
			ts = unescaped
		}
	}

	ts = strings.ReplaceAll(ts, " ", "+")

	a, b, hasSlash := strings.Cut(ts, "/")
	if !hasSlash {
		d, ok := insightsdriver.ParseDuration(a)

		return now.Add(-d), now, ok
	}

	start, errA := parseTime(a)
	end, errB := parseTime(b)

	switch {
	case errA == nil && errB == nil:
	case errA == nil:
		d, ok := insightsdriver.ParseDuration(b)
		if !ok {
			return start, end, false
		}

		end = start.Add(d)
	case errB == nil:
		d, ok := insightsdriver.ParseDuration(a)
		if !ok {
			return start, end, false
		}

		start = end.Add(-d)
	default:
		return start, end, false
	}

	return start, end, end.After(start)
}

func first(q map[string][]string, key string) string {
	for k, v := range q {
		if strings.EqualFold(k, key) && len(v) > 0 {
			return v[0]
		}
	}

	return ""
}

func (h *MetricsHandler) listMetrics(w http.ResponseWriter, r *http.Request) {
	uri := resourceURI(r.URL.Path, metricsSuffix)
	namespace := namespaceFor(r, uri)
	aggs := aggregations(first(r.URL.Query(), "aggregation"))
	names := splitCSV(first(r.URL.Query(), "metricnames"))

	win, ok := parseWindow(r.URL.Query(), h.now())
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest,
			"Invalid timespan or interval. Use an ISO 8601 interval such as 2024-01-01T00:00:00Z/2024-01-01T01:00:00Z and a duration such as PT1M."))

		return
	}

	// The resourceId a compute/storage/etc. mock stamps on its datapoints is
	// the ARM resource id (leading slash); uri is that path without it.
	resourceID := "/" + uri

	value := make([]map[string]any, 0, len(names))
	for _, name := range names {
		value = append(value, h.metricEntry(r.Context(), resourceID, uri, namespace, name, aggs, win))
	}

	region := computedriver.ResourceLocationOf(h.mon, resourceLocation(r, h.router, resourceID))

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{
		"timespan":       win.start.Format(time.RFC3339) + "/" + win.end.Format(time.RFC3339),
		"interval":       win.interval,
		"value":          value,
		"namespace":      namespace,
		"resourceregion": strings.ToLower(strings.ReplaceAll(region, " ", "")),
	})
}

// metricEntry builds one Metric object with a single timeseries whose datapoints
// carry each requested aggregation. When no datapoints fall in the queried
// window, the unit is taken from the metric's platform definition if available,
// falling back to Count.
func (h *MetricsHandler) metricEntry(
	ctx context.Context, resourceID, uri, namespace, name string, aggs []string, win queryWindow,
) map[string]any {
	data, unit := h.timeseriesData(ctx, resourceID, namespace, name, aggs, win)
	if len(data) == 0 {
		unit = h.definitionUnit(ctx, namespace, name)
	}

	return map[string]any{
		fieldID:      "/" + uri + metricsSuffix + "/" + name,
		fieldType:    "Microsoft.Insights/metrics",
		fieldName:    localizable(name),
		"unit":       unit,
		"timeseries": []map[string]any{{"metadatavalues": []any{}, "data": data}},
		"errorCode":  "Success",
	}
}

// listNamespaces answers Metric Namespaces - List: the resource type's
// platform namespace.
func listNamespaces(w http.ResponseWriter, r *http.Request) {
	uri := resourceURI(r.URL.Path, metricNSSuffix)
	ns := namespaceFromURI(uri)

	value := []extensionJSON{}
	if ns != "" {
		value = append(value, extensionJSON{
			ID:             "/" + uri + "/providers/microsoft.insights/metricNamespaces/" + strings.ReplaceAll(ns, "/", "-"),
			Name:           ns,
			Type:           "Microsoft.Insights/metricNamespaces",
			Classification: "Platform",
			Properties: struct {
				Name string `json:"metricNamespaceName"`
			}{Name: ns},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, listJSON[extensionJSON]{Value: value})
}
