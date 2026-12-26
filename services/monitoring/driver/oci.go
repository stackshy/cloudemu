package driver

import (
	"time"
)

// OCIMetric identifies a compartment-scoped metric series. Timestamps and
// Values are populated only by a summarize query.
type OCIMetric struct {
	CompartmentID string
	Namespace     string
	ResourceGroup string
	Name          string
	Dimensions    map[string]string
	Resolution    string
	Timestamps    []time.Time
	Values        []float64
}

// OCIMetricFilter narrows a metric listing. Empty fields match anything.
type OCIMetricFilter struct {
	Namespace     string
	ResourceGroup string
	Name          string
	Dimensions    map[string]string
}

// OCIMetricQuery selects the series to aggregate. Query is OCI's metric query
// language, e.g. CpuUtilization[1m].mean().
type OCIMetricQuery struct {
	Namespace     string
	ResourceGroup string
	Query         string
	Resolution    string
	Dimensions    map[string]string
	StartTime     time.Time
	EndTime       time.Time
}

// OCIAlarmSpec describes an OCI alarm, whose condition is a single query string
// rather than the portable metric/threshold pair.
type OCIAlarmSpec struct {
	DisplayName                string
	CompartmentID              string
	MetricCompartmentID        string
	Namespace                  string
	ResourceGroup              string
	Query                      string
	Resolution                 string
	PendingDuration            string
	Severity                   string
	Body                       string
	MessageFormat              string
	RepeatNotificationDuration string
	Destinations               []string
	FreeformTags               map[string]string
	DefinedTags                map[string]map[string]any //clonegen:tree
	IsEnabled                  bool
}

// OCIAlarm is a stored alarm with its generated identity and current status.
type OCIAlarm struct {
	ID             string
	Spec           OCIAlarmSpec
	Status         string // "FIRING", "OK" or "SUSPENDED"
	LifecycleState string
	TimeCreated    time.Time
	TimeUpdated    time.Time
	TimeTriggered  time.Time
}
