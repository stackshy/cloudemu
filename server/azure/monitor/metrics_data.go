package monitor

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// defaultMetricUnit is the unit reported for a metric with no data. Count is
// also the Azure metric definition default.
const defaultMetricUnit = "Count"

// unitUnspecified is the Azure MetricUnit for data stored without a unit.
const unitUnspecified = "Unspecified"

// azureUnit turns a stored unit into an Azure MetricUnit. Data put with no
// unit, or with the CloudWatch-only None, is Unspecified.
func azureUnit(stored string) string {
	if stored == "" || stored == "None" {
		return unitUnspecified
	}

	return stored
}

// wideWindowYears bounds the window metricDefinitions reads a metric's stored
// unit over, so every datapoint (backfilled around a VM's launch time under a
// fake clock) counts.
const wideWindowYears = 50

// wideWindow is the window metricDefinitions reads stored units over.
func wideWindow(now time.Time) queryWindow {
	return queryWindow{start: time.Unix(0, 0), end: now.AddDate(wideWindowYears, 0, 0), period: defaultIntervalS}
}

// defaultIntervalS is the PT1M interval in seconds.
const defaultIntervalS = 60

// aggregationKey pairs an Azure aggregation name with the driver statistic and
// the JSON field it renders as.
type aggregationKey struct {
	azure string // "average", "minimum", "maximum", "total", "count"
	stat  string // driver Stat
	field string // JSON field in a MetricValue
}

//nolint:gochecknoglobals // static lookup table
var aggregationTable = map[string]aggregationKey{
	"average": {azure: "average", stat: "Average", field: "average"},
	"minimum": {azure: "minimum", stat: "Minimum", field: "minimum"},
	"maximum": {azure: "maximum", stat: "Maximum", field: "maximum"},
	"total":   {azure: "total", stat: "Sum", field: "total"},
	"count":   {azure: "count", stat: "SampleCount", field: "count"},
}

// aggregations parses the comma-separated aggregation query, defaulting to
// average when none is supplied.
func aggregations(raw string) []string {
	names := splitCSV(strings.ToLower(raw))
	if len(names) == 0 {
		return []string{"average"}
	}

	out := make([]string, 0, len(names))

	for _, n := range names {
		if _, ok := aggregationTable[n]; ok {
			out = append(out, n)
		}
	}

	if len(out) == 0 {
		return []string{"average"}
	}

	return out
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}

	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}

	return out
}

func localizable(v string) map[string]string {
	return map[string]string{"value": v, "localizedValue": v}
}

// timeseriesData builds the datapoint array for one metric, one row per bucket
// timestamp, carrying every requested aggregation. Buckets are keyed by
// timestamp so multiple aggregation queries align. resourceID scopes the
// query to the one resource the metrics were requested against (the ARM
// resourceUri the request path hangs off of) so two resources sharing a
// namespace+metric name never bleed into each other's datapoints. It also
// returns the Azure unit of the stored data, or defaultMetricUnit when there
// is no data.
func (h *MetricsHandler) timeseriesData(
	ctx context.Context, resourceID, namespace, name string, aggs []string, win queryWindow,
) (data []map[string]any, unit string) {
	order := []time.Time{}
	rows := map[time.Time]map[string]any{}
	unit = defaultMetricUnit

	for _, agg := range aggs {
		key := aggregationTable[agg]
		res, err := h.mon.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace:  namespace,
			MetricName: name,
			Dimensions: map[string]string{"resourceId": resourceID},
			StartTime:  win.bucketStart(),
			EndTime:    win.end,
			Period:     win.period,
			Stat:       key.stat,
		})

		if err != nil || res == nil {
			continue
		}

		if len(res.Timestamps) > 0 {
			unit = azureUnit(res.Unit)
		}

		for i, ts := range res.Timestamps {
			row, ok := rows[ts]
			if !ok {
				row = map[string]any{"timeStamp": ts.UTC().Format(time.RFC3339)}
				rows[ts] = row

				order = append(order, ts)
			}

			row[key.field] = res.Values[i]
		}
	}

	return orderedRows(order, rows), unit
}

func orderedRows(order []time.Time, rows map[time.Time]map[string]any) []map[string]any {
	sortTimes(order)

	out := make([]map[string]any, 0, len(order))
	for _, ts := range order {
		out = append(out, rows[ts])
	}

	return out
}

func sortTimes(ts []time.Time) {
	for i := 1; i < len(ts); i++ {
		for j := i; j > 0 && ts[j].Before(ts[j-1]); j-- {
			ts[j], ts[j-1] = ts[j-1], ts[j]
		}
	}
}

// listDefinitions serves metricDefinitions: the platform metrics Azure
// defines for the resource type, plus any other metric the driver holds in the
// resource's namespace.
func (h *MetricsHandler) listDefinitions(w http.ResponseWriter, r *http.Request) {
	uri := resourceURI(r.URL.Path, metricDefsSuffix)
	namespace := namespaceFor(r, uri)

	names, err := h.mon.ListMetrics(r.Context(), namespace)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var catalog []mondriver.MetricDefinition

	if l, ok := h.mon.(mondriver.MetricDefinitionLister); ok {
		if catalog, err = l.ListMetricDefinitions(r.Context(), namespace); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	value := make([]map[string]any, 0, len(catalog)+len(names))
	seen := map[string]bool{}

	for _, def := range catalog {
		seen[def.Name] = true
		unit := h.storedUnit(r, uri, namespace, def.Name, def.Unit)
		value = append(value, definitionEntry(uri, namespace, def.Name, unit, def.PrimaryAggregation))
	}

	for _, name := range names {
		if !seen[name] {
			value = append(value, definitionEntry(uri, namespace, name, h.storedUnit(r, uri, namespace, name, defaultMetricUnit), "Average"))
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

// definitionUnit returns the unit from the driver's platform metric catalog for
// namespace/name, or defaultMetricUnit when no definition matches.
func (h *MetricsHandler) definitionUnit(ctx context.Context, namespace, name string) string {
	l, ok := h.mon.(mondriver.MetricDefinitionLister)
	if !ok {
		return defaultMetricUnit
	}

	defs, err := l.ListMetricDefinitions(ctx, namespace)
	if err != nil {
		return defaultMetricUnit
	}

	for _, def := range defs {
		if strings.EqualFold(def.Name, name) && def.Unit != "" {
			return def.Unit
		}
	}

	return defaultMetricUnit
}

// storedUnit returns the unit this resource's data was stored with, or fallback
// when it has none.
func (h *MetricsHandler) storedUnit(r *http.Request, uri, namespace, name, fallback string) string {
	data, unit := h.timeseriesData(r.Context(), "/"+uri, namespace, name, []string{"count"}, wideWindow(h.now()))
	if len(data) == 0 {
		return fallback
	}

	return unit
}

// aggTotal is the Total aggregation type.
const aggTotal = "Total"

func supportedAggregations() []string {
	return []string{"None", "Average", defaultMetricUnit, "Minimum", "Maximum", aggTotal}
}

func definitionEntry(uri, namespace, name, unit, primary string) map[string]any {
	return map[string]any{
		fieldID:                     "/" + uri + metricDefsSuffix + "/" + name,
		"resourceId":                "/" + uri,
		"namespace":                 namespace,
		fieldName:                   localizable(name),
		"unit":                      unit,
		"primaryAggregationType":    primary,
		"supportedAggregationTypes": supportedAggregations(),
		"metricAvailabilities":      []map[string]any{{"timeGrain": defaultIntervalPT, "retention": "P93D"}},
	}
}
