package metricstore

import "time"

const day = 24 * time.Hour

// maxValuesPerBucket is how many distinct values a bucket keeps for the
// percentiles. maxInternalSeries bounds the series the emulator's own metrics
// may create in one monitoring service.
const (
	maxValuesPerBucket = 1_000
	maxInternalSeries  = 100_000
)

// Tier says how long datapoints stay at a resolution. A Resolution of 0 keeps
// each timestamp as it was written.
type Tier struct{ MaxAge, Resolution time.Duration }

// Policy is what one cloud's monitoring service keeps.
type Policy struct {
	// Service names the store in its log line.
	Service string
	// Tiers run from the newest data to the oldest. Each Resolution divides
	// the next one, and data older than the last tier is dropped.
	Tiers []Tier
	// TiersOf replaces Tiers in a service that keeps some namespaces longer
	// than others. Tiers is then unused.
	TiersOf func(namespace string) []Tier
	// MaxValuesPerBucket is how many distinct values a bucket keeps. A value
	// beyond it counts as the nearest one kept, so percentiles become
	// approximate; count, sum, minimum and maximum stay exact.
	MaxValuesPerBucket int
	// MaxSeries is how many series there may be before new series of the
	// emulator's own metrics are dropped. Series written through the API are
	// never dropped.
	MaxSeries int
}

// CloudWatchPolicy is the CloudWatch retention schedule: under a minute for 3
// hours, 1 minute for 15 days, 5 minutes for 63 days and 1 hour for 455 days. See
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/cloudwatch_concepts.html#metrics-retention.
//
// CloudWatch keeps the first tier only for data put with StorageResolution 1.
// The emulator does not read that field and keeps it for every metric.
func CloudWatchPolicy() Policy {
	return Policy{
		Service: "aws/cloudwatch",
		Tiers: []Tier{
			{MaxAge: 3 * time.Hour, Resolution: time.Second},
			{MaxAge: 15 * day, Resolution: time.Minute},
			{MaxAge: 63 * day, Resolution: 5 * time.Minute},
			{MaxAge: 455 * day, Resolution: time.Hour},
		},
		MaxValuesPerBucket: maxValuesPerBucket,
		MaxSeries:          maxInternalSeries,
	}
}

// azureMonitorRetention is how long Azure Monitor keeps a metric.
const azureMonitorRetention = 93 * day

// AzureMonitorPolicy keeps metrics for 93 days at one minute, as Azure Monitor
// does for platform and custom metrics. See
// https://learn.microsoft.com/azure/azure-monitor/metrics/data-platform-metrics#retention-of-metrics.
func AzureMonitorPolicy() Policy {
	return Policy{
		Service:            "azure/monitor",
		Tiers:              []Tier{{MaxAge: azureMonitorRetention, Resolution: time.Minute}},
		MaxValuesPerBucket: maxValuesPerBucket,
		MaxSeries:          maxInternalSeries,
	}
}

// The Cloud Monitoring retention. A user-written series takes one point in 5
// seconds, so a bucket of 5 seconds holds each point as it was written.
const (
	cloudMonitoringSampled   = 42 * day
	cloudMonitoringLong      = 730 * day
	cloudMonitoringLongSteps = 10 * time.Minute
)

// CloudMonitoringPolicy keeps a metric for 6 weeks as it was sampled. The
// user-written metrics and those of the large Google Cloud services stay for 24
// months at 10 minutes, and Prometheus metrics get to 1 minute after a week. See
// https://cloud.google.com/monitoring/quotas#data_retention_policy.
func CloudMonitoringPolicy() Policy {
	long := Tier{MaxAge: cloudMonitoringLong, Resolution: cloudMonitoringLongSteps}
	minutes := Tier{MaxAge: cloudMonitoringSampled, Resolution: time.Minute}

	written := []Tier{{MaxAge: cloudMonitoringSampled, Resolution: cloudMonitoringMinGap}, long}
	prometheus := []Tier{{MaxAge: 7 * day, Resolution: cloudMonitoringMinGap}, minutes, long}
	service := []Tier{minutes, long}
	other := []Tier{minutes}

	return Policy{
		Service: "gcp/monitoring",
		TiersOf: func(namespace string) []Tier {
			switch namespace {
			case "custom.googleapis.com", "workload.googleapis.com", "external.googleapis.com", "agent.googleapis.com":
				return written
			case "prometheus.googleapis.com":
				return prometheus
			case "compute.googleapis.com", "container.googleapis.com", "kubernetes.io", "storage.googleapis.com",
				"bigquery.googleapis.com", "cloudsql.googleapis.com", "loadbalancing.googleapis.com":
				return service
			default:
				return other
			}
		},
		MaxValuesPerBucket: maxValuesPerBucket,
		MaxSeries:          maxInternalSeries,
	}
}

// tiersOf returns the tiers of the metrics of a namespace.
func (p *Policy) tiersOf(namespace string) []Tier {
	if p.TiersOf != nil {
		return p.TiersOf(namespace)
	}

	return p.Tiers
}

// place finds the tier that holds a datapoint of time at, and the start of its
// bucket there: the finest tier whose bucket is still young enough. ok is
// false for data older than the last tier.
func place(tiers []Tier, at, now time.Time) (tier int, start time.Time, ok bool) {
	for i, t := range tiers {
		start = at.Truncate(t.Resolution).UTC()
		if now.Sub(start) <= t.MaxAge {
			return i, start, true
		}
	}

	return 0, start, false
}
