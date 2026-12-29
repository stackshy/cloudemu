package cloudwatch

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// describeAlarmsForMetricInput is the shared DescribeAlarmsForMetric request.
type describeAlarmsForMetricInput struct {
	Namespace         string         `cbor:"Namespace"`
	MetricName        string         `cbor:"MetricName"`
	Dimensions        []dimensionCBR `cbor:"Dimensions,omitempty"`
	Statistic         string         `cbor:"Statistic,omitempty"`
	ExtendedStatistic string         `cbor:"ExtendedStatistic,omitempty"`
	Period            int            `cbor:"Period,omitempty"`
	Unit              string         `cbor:"Unit,omitempty"`
}

func (h *Handler) describeAlarmsForMetricCore(
	ctx context.Context, in *describeAlarmsForMetricInput,
) ([]mondriver.AlarmInfo, error) {
	finder, ok := h.monitoring.(mondriver.MetricAlarmFinder)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "DescribeAlarmsForMetric not supported")
	}

	return finder.DescribeAlarmsForMetric(ctx, &mondriver.AlarmMetricFilter{
		Namespace: in.Namespace, MetricName: in.MetricName, Dimensions: toDimensionMap(in.Dimensions),
		Statistic: in.Statistic, ExtendedStatistic: in.ExtendedStatistic, Period: in.Period, Unit: in.Unit,
	})
}
