package metricstore

import (
	"math"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The PutMetricData limits. See
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/cloudwatch_limits.html
// for the entries of a request and
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/API_MetricDatum.html
// for the dimensions of a metric and the range of a value.
const (
	cloudWatchMaxEntries    = 1_000
	cloudWatchMaxDimensions = 30
	cloudWatchValueExponent = 360
)

// CheckCloudWatchPut returns an InvalidArgument error for a PutMetricData
// request over its quota. The caller stores nothing of a refused request.
func CheckCloudWatchPut(data []driver.MetricDatum) error {
	if len(data) > cloudWatchMaxEntries {
		return errors.Newf(errors.InvalidArgument, "The collection MetricData must not have a size greater than %d.", cloudWatchMaxEntries)
	}

	for i := range data {
		d := &data[i]

		if len(d.Dimensions) > cloudWatchMaxDimensions {
			return errors.Newf(errors.InvalidArgument,
				"The collection MetricData.member.%d.Dimensions must not have a size greater than %d.", i+1, cloudWatchMaxDimensions)
		}

		if outOfRange(d.Value) || slices.ContainsFunc(d.Values, outOfRange) || slices.ContainsFunc(d.Counts, outOfRange) ||
			(d.StatisticValues != nil && setOutOfRange(d.StatisticValues)) {
			return errors.Newf(errors.InvalidArgument,
				"The values of MetricData.member.%d must be numbers in the range of -2^%d to 2^%d.",
				i+1, cloudWatchValueExponent, cloudWatchValueExponent)
		}
	}

	return nil
}

func setOutOfRange(s *driver.StatisticSet) bool {
	return outOfRange(s.SampleCount) || outOfRange(s.Sum) || outOfRange(s.Minimum) || outOfRange(s.Maximum)
}

func outOfRange(v float64) bool {
	return math.IsNaN(v) || math.Abs(v) > math.Ldexp(1, cloudWatchValueExponent)
}
