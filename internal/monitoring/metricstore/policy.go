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

// place finds the tier that holds a datapoint of time at, and the start of its
// bucket there: the finest tier whose bucket is still young enough. ok is
// false for data older than the last tier.
func (p *Policy) place(at, now time.Time) (tier int, start time.Time, ok bool) {
	for i, t := range p.Tiers {
		start = at.Truncate(t.Resolution).UTC()
		if now.Sub(start) <= t.MaxAge {
			return i, start, true
		}
	}

	return 0, start, false
}
