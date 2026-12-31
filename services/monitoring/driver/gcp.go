package driver

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// GCP resource kinds served by GCPMonitoring. Each value is the collection
// segment of the resource name.
const (
	GCPAlertPolicies        = "alertPolicies"
	GCPNotificationChannels = "notificationChannels"
	GCPMetricDescriptors    = "metricDescriptors"
	GCPUptimeCheckConfigs   = "uptimeCheckConfigs"
	GCPGroups               = "groups"
	GCPServices             = "services"
	GCPServiceObjectives    = "serviceLevelObjectives"
	GCPSnoozes              = "snoozes"
	// The two catalogs are read-only.
	GCPMonitoredResourceDescriptors = "monitoredResourceDescriptors"
	GCPChannelDescriptors           = "notificationChannelDescriptors"
)

// GCPPointMeta is the Cloud Monitoring identity of one written point.
type GCPPointMeta struct {
	Project        string
	MetricLabels   map[string]string
	ResourceType   string
	ResourceLabels map[string]string
	MetricKind     string
	ValueType      string
	StartTime      time.Time
	BoolValue      *bool          `json:",omitempty"`
	Int64Value     *int64         `json:",omitempty"`
	StringValue    *string        `json:",omitempty"`
	Distribution   map[string]any `json:",omitempty"`
}

// GCPValue is a Cloud Monitoring TypedValue. Exactly one field is set.
type GCPValue struct {
	Bool         *bool
	Int64        *int64
	Double       *float64
	String       *string
	Distribution map[string]any
}

// GCPPoint is one point of a time series.
type GCPPoint struct {
	StartTime time.Time
	EndTime   time.Time
	Value     GCPValue
}

// GCPTimeSeries is a Cloud Monitoring time series. Points are newest first.
type GCPTimeSeries struct {
	MetricType     string
	MetricLabels   map[string]string
	ResourceType   string
	ResourceLabels map[string]string
	MetricKind     string
	ValueType      string
	Unit           string
	Points         []GCPPoint
}

// GCPAggregation is the Cloud Monitoring Aggregation message.
type GCPAggregation struct {
	AlignmentPeriod    time.Duration
	PerSeriesAligner   string
	CrossSeriesReducer string
	GroupByFields      []string
}

// GCPTimeSeriesQuery selects series for timeSeries.list.
type GCPTimeSeriesQuery struct {
	Project     string
	Filter      string
	StartTime   time.Time
	EndTime     time.Time
	Aggregation *GCPAggregation
	Secondary   *GCPAggregation
}

// ParseGCPDuration reads a google.protobuf.Duration in its JSON form: decimal
// seconds with the suffix "s" and an optional leading sign, such as "60s",
// "+60s" or "1.5s".
func ParseGCPDuration(s string) (time.Duration, bool) {
	seconds, ok := strings.CutSuffix(s, "s")
	if !ok || strings.Trim(seconds, "+-.0123456789") != "" {
		return 0, false
	}

	d, err := time.ParseDuration(s)

	return d, err == nil
}

// Key identifies the series among those of its project; time series are listed
// in its order.
func (s *GCPTimeSeries) Key() string {
	var b strings.Builder

	b.WriteString(s.MetricType + "|" + s.ResourceType)

	for _, labels := range []map[string]string{s.MetricLabels, s.ResourceLabels} {
		b.WriteByte('|')

		for _, k := range slices.Sorted(maps.Keys(labels)) {
			b.WriteString(k + "=" + strconv.Quote(labels[k]) + ";")
		}
	}

	return b.String()
}

// GCPMonitoring is the optional Cloud Monitoring surface of a monitoring
// backend. Resources are JSON documents in their REST shape, addressed by full
// resource name (projects/{p}/{kind}/{id}).
type GCPMonitoring interface {
	// GCPCreate creates a resource under parent (projects/{p}, or a service
	// name for SLOs). id is the caller-chosen id, empty to have one assigned.
	GCPCreate(ctx context.Context, kind, parent, id string, doc map[string]any) (map[string]any, error)
	GCPGet(ctx context.Context, kind, name string) (map[string]any, error)
	GCPList(ctx context.Context, kind, parent, filter string) ([]map[string]any, error)
	// GCPListOrder returns the place of each resource GCPList lists, by name, in
	// the order of creation. It is empty for a kind listed in name order.
	GCPListOrder(ctx context.Context, kind, parent string) (map[string]uint64, error)
	// GCPUpdate applies doc to the named resource. An empty mask replaces it.
	GCPUpdate(ctx context.Context, kind, name string, doc map[string]any, mask []string) (map[string]any, error)
	GCPDelete(ctx context.Context, kind, name string, force bool) error

	GCPWriteTimeSeries(ctx context.Context, project string, series []GCPTimeSeries) error
	GCPListTimeSeries(ctx context.Context, q *GCPTimeSeriesQuery) ([]GCPTimeSeries, error)
}
