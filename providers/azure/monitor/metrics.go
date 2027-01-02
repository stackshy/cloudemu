package monitor

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// minPeriodSeconds is one minute, the resolution Azure Monitor keeps metrics
// at. A shorter period cannot be read or alerted on.
const minPeriodSeconds = 60

const (
	dimResourceID    = "resourceId"
	dimContainerName = "containerName"

	// storageAccountType is the type part of a storage account id, in lower case.
	storageAccountType = "/providers/microsoft.storage/storageaccounts/"
)

// PutMetricData stores custom metrics and evaluates the alerts on them. A call
// over a custom metric limit stores nothing.
func (m *Mock) PutMetricData(_ context.Context, data []driver.MetricDatum) error {
	if len(data) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "metric data is required")
	}

	if err := m.metrics.CheckAzurePut(data); err != nil {
		return err
	}

	m.storeMetrics(data, metricstore.OriginAPI)

	return nil
}

// AutoMetrics is the Azure Monitor that the other emulated services send their
// platform metrics to. Such a write has no custom metric limits, and it cannot
// add series past the emulator's cap.
type AutoMetrics struct{ *Mock }

// AutoMetrics returns the view of m for the other services.
func (m *Mock) AutoMetrics() AutoMetrics { return AutoMetrics{Mock: m} }

// PutMetricData stores metrics an emulated service sends about itself.
func (a AutoMetrics) PutMetricData(_ context.Context, data []driver.MetricDatum) error {
	a.storeMetrics(data, metricstore.OriginInternal)

	return nil
}

// storeMetrics stores datapoints and evaluates the alerts on their metrics. A
// datum without a timestamp is stamped with the time it is received.
func (m *Mock) storeMetrics(data []driver.MetricDatum, origin metricstore.Origin) {
	received := m.opts.Clock.Now()
	updated := make(map[metricstore.Metric]bool)

	for i := range data {
		d := data[i]
		if d.Timestamp.IsZero() {
			d.Timestamp = received.UTC()
		}

		m.metrics.Put(&d, origin)

		updated[metricstore.Metric{Namespace: d.Namespace, Name: d.MetricName}] = true
	}

	m.evaluateMetricAlarms(updated)
}

// datums reads the data in [from, to) of every series of a metric whose
// dimensions match, oldest first, limited to a unit unless it is empty.
func (m *Mock) datums(
	namespace, name, unit string, match func(dims map[string]string) bool, from, to time.Time, period int,
) []driver.MetricDatum {
	var out []driver.MetricDatum

	for _, s := range m.metrics.Match(namespace, name, nil) {
		if s.Key.Namespace == namespace && s.Key.Name == name && match(s.Dimensions) {
			out = append(out, m.metrics.Query(s.Key, from, to, time.Duration(periodOrDefault(period))*time.Second)...)
		}
	}

	out = slices.DeleteFunc(out, func(d driver.MetricDatum) bool { return !alarmeval.MatchUnit(d.Unit, unit) })
	slices.SortStableFunc(out, func(a, b driver.MetricDatum) int { return a.Timestamp.Compare(b.Timestamp) })

	return out
}

func periodOrDefault(period int) int { return max(period, minPeriodSeconds) }

// GetMetricData aggregates one metric over the periods of the query. The start
// is rounded down to the minute, the resolution of the stored data.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) GetMetricData(_ context.Context, input driver.GetMetricInput) (*driver.MetricDataResult, error) {
	start := m.metrics.Align(input.Namespace, input.StartTime)
	match := func(dims map[string]string) bool { return matchDimensions(dims, input.Dimensions) }
	data := m.datums(input.Namespace, input.MetricName, input.Unit, match, start, input.EndTime, input.Period)

	return buildMetricResult(data, start, periodOrDefault(input.Period), input.Stat), nil
}

func buildMetricResult(data []driver.MetricDatum, start time.Time, period int, stat string) *driver.MetricDataResult {
	// The wire layer reads the stored unit from here.
	result := &driver.MetricDataResult{Timestamps: []time.Time{}, Values: []float64{}, Unit: unitOf(data)}

	// Count in whole seconds, so a long period cannot overflow a Duration.
	step := int64(period)
	bucket := func(ts time.Time) int64 { return (ts.Unix() - start.Unix()) / step }

	// data is sorted, so each period's datapoints are a contiguous run.
	for from := 0; from < len(data); {
		idx := bucket(data[from].Timestamp)

		to := from + 1
		for to < len(data) && bucket(data[to].Timestamp) == idx {
			to++
		}

		if v, ok := alarmeval.StatValue(data[from:to], stat); ok {
			result.Timestamps = append(result.Timestamps, time.Unix(start.Unix()+idx*step, 0).UTC())
			result.Values = append(result.Values, v)
		}

		from = to
	}

	return result
}

// unitOf returns the first non-empty unit among the datums, or "" if none has one.
func unitOf(data []driver.MetricDatum) string {
	for i := range data {
		if data[i].Unit != "" {
			return data[i].Unit
		}
	}

	return ""
}

// ListMetrics returns unique metric names for the given namespace.
func (m *Mock) ListMetrics(_ context.Context, namespace string) ([]string, error) {
	names := []string{}

	// The series come sorted, so equal names are next to each other.
	for _, s := range m.metrics.Match(namespace, "", nil) {
		if s.Key.Namespace == namespace {
			names = append(names, s.Key.Name)
		}
	}

	return slices.Compact(names), nil
}

// alarmMetrics lists the metrics an alert reads: its own and those of its
// criteria.
func alarmMetrics(a *alarmData) []metricstore.Metric {
	out := make([]metricstore.Metric, 0, 1+len(a.Criteria))
	out = append(out, metricstore.Metric{Namespace: a.Namespace, Name: a.MetricName})

	for i := range a.Criteria {
		out = append(out, metricstore.Metric{Namespace: a.Criteria[i].Namespace, Name: a.Criteria[i].MetricName})
	}

	return out
}

// matchDimensions reports whether a datum belongs to the exact metric series a
// Metrics-List read query identifies. Reading a specific timeseries treats each
// unique dimension combination as a distinct series, so the sets must match
// exactly: a query with fewer (or no) dimensions does not match a datum
// published with a superset. The "resourceId" dimension is compared with
// resourceIDMatch rather than exact equality: cloudemu does not enforce a
// single subscription across a deployment (the wire layer accepts requests
// under any subscription id), so the subscription segment of an ARM resource
// id can legitimately differ between how a resource was minted and how a
// caller's request path addresses it.
func matchDimensions(dataDims, filterDims map[string]string) bool {
	if len(dataDims) != len(filterDims) {
		return false
	}

	return dimensionsContain(dataDims, filterDims)
}

// matchAlarmDimensions reports whether a datum contributes to a metric alert's
// evaluation. Azure Monitor metric-alert semantics differ from a raw metric read
// (and from CloudWatch's exact-series alarms): a criterion with no dimension
// filter aggregates across ALL timeseries of the metric/namespace, so a
// dimensionless alert matches every datum (including ones published with a
// resourceId or other dimensions). When dimension filters are present, a datum
// matches if its dimensions CONTAIN all of the filters (a superset is allowed);
// only a missing or mismatched filter dimension rejects it.
func matchAlarmDimensions(dataDims, filterDims map[string]string) bool {
	if len(filterDims) == 0 {
		return true
	}

	return dimensionsContain(dataDims, filterDims)
}

// dimensionsContain reports whether dataDims satisfies every (k,v) in filterDims,
// comparing the "resourceId" dimension per resourceMatch and all others by
// exact equality.
func dimensionsContain(dataDims, filterDims map[string]string) bool {
	for k, v := range filterDims {
		if k == dimResourceID {
			if !resourceMatch(dataDims, v) {
				return false
			}

			continue
		}

		if dataDims[k] != v {
			return false
		}
	}

	return true
}

// resourceMatch reports whether a datum belongs to the resource id. The blob
// service stamps its datapoints with their container only; they belong to the
// storage account that holds it, which is where Azure reports them.
func resourceMatch(dataDims map[string]string, id string) bool {
	container, ok := dataDims[dimContainerName]
	if _, stamped := dataDims[dimResourceID]; !ok || stamped {
		return resourceIDMatch(dataDims[dimResourceID], id)
	}

	account, _ := storagedriver.SplitAzureContainerKey(container)
	if account == "" {
		account = storagedriver.AzureDefaultStorageAccount
	}

	want, name := path.Split(strings.ToLower(id))

	return strings.HasSuffix(want, storageAccountType) && strings.EqualFold(name, account)
}

// resourceIDMatch compares two Azure ARM resource ids by their
// "resourceGroups/..." tail (case-insensitive), ignoring the leading
// "/subscriptions/{id}" segment and any case difference in between.
func resourceIDMatch(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}

	return strings.EqualFold(resourceScope(a), resourceScope(b))
}

// resourceScope returns the portion of an ARM resource id starting at
// "resourceGroups/...", or the id unchanged when that marker isn't found
// (e.g. a bare internal instance id from a caller that bypassed the ARM
// wire layer).
func resourceScope(id string) string {
	const marker = "/resourcegroups/"

	idx := strings.Index(strings.ToLower(id), marker)
	if idx < 0 {
		return id
	}

	return id[idx+1:]
}

// defaultResourceRegion is the region of a resource that names none.
const defaultResourceRegion = "eastus"

// ResourceLocation returns requested, or the default region when it is empty.
//
//cloudemu:nointercept reads no state, so there is nothing to record or fail
func (*Mock) ResourceLocation(requested string) string {
	return cmp.Or(requested, defaultResourceRegion)
}
