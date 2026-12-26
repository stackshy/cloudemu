package metricstore

import (
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// cloudMonitoringMinGap is how far apart the end times of the points of one
// user-written series have to be. See
// https://cloud.google.com/monitoring/quotas#custom_metrics_quotas.
const cloudMonitoringMinGap = 5 * time.Second

// PutCloudMonitoringPoint adds a point of timeSeries.create. A point that is
// not newer than the newest of its series, or less than 5 seconds after it, is
// an InvalidArgument and is not stored.
func (s *Store) PutCloudMonitoringPoint(d *driver.MetricDatum) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ser := s.series[KeyOf(d.Namespace, d.MetricName, d.Dimensions)]; ser != nil && !ser.empty() {
		newest := ser.newest().time()

		if !d.Timestamp.After(newest) {
			return errors.New(errors.InvalidArgument, "Points must be written in order. One or more of the points "+
				"specified had an older end time than the most recent point")
		}

		if d.Timestamp.Sub(newest) < cloudMonitoringMinGap {
			return errors.New(errors.InvalidArgument, "One or more points were written more frequently than the "+
				"maximum sampling period configured for the metric")
		}
	}

	s.putLocked(d, OriginAPI)

	return nil
}
