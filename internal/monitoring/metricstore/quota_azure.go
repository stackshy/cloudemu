package metricstore

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The custom metric limits of Azure Monitor. A time series is active while it
// had a value published in the past 12 hours. See
// https://learn.microsoft.com/azure/azure-monitor/metrics/metrics-custom-overview#quotas-and-limits.
const (
	azureMaxDimensions   = 10
	azureMaxStringLength = 256
	azureMaxActiveSeries = 50_000
	azureActiveFor       = 12 * time.Hour

	// azurePlatformPrefix starts the namespaces of platform metrics, which do
	// not count as custom ones.
	azurePlatformPrefix = "microsoft."
)

// CheckAzurePut returns the error of a custom metric write over an Azure
// Monitor limit: InvalidArgument for a malformed metric and Throttled for more
// active time series than a subscription may have. The caller stores nothing
// of a refused write.
func (s *Store) CheckAzurePut(data []driver.MetricDatum) error {
	for i := range data {
		if err := checkAzureDatum(&data[i]); err != nil {
			return err
		}
	}

	if s.activeCustomSeries(data) > azureMaxActiveSeries {
		return errors.Newf(errors.Throttled,
			"Custom metrics are throttled: the subscription has more than %d active time series in the region.", azureMaxActiveSeries)
	}

	return nil
}

func checkAzureDatum(d *driver.MetricDatum) error {
	if len(d.Dimensions) > azureMaxDimensions {
		return errors.Newf(errors.InvalidArgument, "Metric %q has %d dimension keys, the limit is %d.",
			d.MetricName, len(d.Dimensions), azureMaxDimensions)
	}

	names := []string{d.Namespace, d.MetricName}
	for k, v := range d.Dimensions {
		names = append(names, k, v)
	}

	if slices.ContainsFunc(names, func(v string) bool { return utf8.RuneCountInString(v) > azureMaxStringLength }) {
		return errors.Newf(errors.InvalidArgument,
			"The namespace, name, dimension keys and dimension values of a metric are limited to %d characters.", azureMaxStringLength)
	}

	if notANumber(d.Value) || slices.ContainsFunc(d.Values, notANumber) || slices.ContainsFunc(d.Counts, notANumber) ||
		(d.StatisticValues != nil && setNotANumber(d.StatisticValues)) {
		return errors.Newf(errors.InvalidArgument, "The values of metric %q must be numbers.", d.MetricName)
	}

	return nil
}

// activeCustomSeries is how many custom series are active once data is stored.
// It is 0 while the store is too small to be over the limit.
func (s *Store) activeCustomSeries(data []driver.MetricDatum) int {
	since := s.clock.Now().Add(-azureActiveFor)

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.series)+len(data) <= azureMaxActiveSeries {
		return 0
	}

	active := map[SeriesKey]struct{}{}

	for k, ser := range s.series {
		if customNamespace(k.Namespace) && !ser.received.Before(since) {
			active[k] = struct{}{}
		}
	}

	stored := len(active)

	for i := range data {
		if d := &data[i]; customNamespace(d.Namespace) {
			active[KeyOf(d.Namespace, d.MetricName, d.Dimensions)] = struct{}{}
		}
	}

	// A write to series that are already active adds none.
	if len(active) == stored {
		return 0
	}

	return len(active)
}

func customNamespace(ns string) bool {
	return !strings.HasPrefix(strings.ToLower(ns), azurePlatformPrefix)
}

func setNotANumber(s *driver.StatisticSet) bool {
	return notANumber(s.SampleCount) || notANumber(s.Sum) || notANumber(s.Minimum) || notANumber(s.Maximum)
}

func notANumber(v float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) }
