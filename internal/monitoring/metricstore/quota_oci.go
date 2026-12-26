package metricstore

import (
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// ociMonitoringRetention is how long OCI Monitoring stores metric data.
const ociMonitoringRetention = 90 * day

// OCIMonitoringPolicy keeps metrics for 90 days at one minute, the finest
// interval a query can ask for. See
// https://docs.oracle.com/iaas/Content/Monitoring/Concepts/monitoringoverview.htm.
func OCIMonitoringPolicy() Policy {
	return Policy{
		Service:            "oci/monitoring",
		Tiers:              []Tier{{MaxAge: ociMonitoringRetention, Resolution: time.Minute}},
		MaxValuesPerBucket: maxValuesPerBucket,
		MaxSeries:          maxInternalSeries,
	}
}

// The limits of PostMetricData. See
// https://docs.oracle.com/iaas/api/#/en/monitoring/20180401/MetricData/PostMetricData.
const (
	ociMaxStreams    = 50
	ociMaxDimensions = 20
	ociMaxPast       = 2 * time.Hour
	ociMaxFuture     = 10 * time.Minute
)

// CheckOCIPut returns the InvalidArgument of a PostMetricData call over an OCI
// Monitoring limit. A datum without a timestamp is of now. The caller stores
// nothing of a refused call.
func (s *Store) CheckOCIPut(data []driver.MetricDatum) error {
	now := s.clock.Now()
	streams := map[SeriesKey]struct{}{}

	for i := range data {
		if err := checkOCIDatum(&data[i], now); err != nil {
			return err
		}

		streams[KeyOf(data[i].Namespace, data[i].MetricName, data[i].Dimensions)] = struct{}{}
	}

	if len(streams) > ociMaxStreams {
		return errors.Newf(errors.InvalidArgument, "the request has %d unique metric streams, the limit is %d", len(streams), ociMaxStreams)
	}

	return nil
}

func checkOCIDatum(d *driver.MetricDatum, now time.Time) error {
	if len(d.Dimensions) > ociMaxDimensions {
		return errors.Newf(errors.InvalidArgument, "metric %q has %d dimensions, the limit is %d",
			d.MetricName, len(d.Dimensions), ociMaxDimensions)
	}

	if notANumber(d.Value) || slices.ContainsFunc(d.Values, notANumber) || slices.ContainsFunc(d.Counts, notANumber) ||
		(d.StatisticValues != nil && setNotANumber(d.StatisticValues)) {
		return errors.Newf(errors.InvalidArgument, "the values of metric %q must be numbers", d.MetricName)
	}

	if at := d.Timestamp; !at.IsZero() && (now.Sub(at) >= ociMaxPast || at.Sub(now) >= ociMaxFuture) {
		return errors.Newf(errors.InvalidArgument,
			"timestamp %s of metric %q must be less than 2 hours in the past and less than 10 minutes in the future",
			at.UTC().Format(time.RFC3339), d.MetricName)
	}

	return nil
}
