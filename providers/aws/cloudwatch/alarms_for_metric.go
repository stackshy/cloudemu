package cloudwatch

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// DescribeAlarmsForMetric returns the alarms on exactly this metric, by name.
// The dimensions have to be the full set.
func (m *Mock) DescribeAlarmsForMetric(ctx context.Context, f *driver.AlarmMetricFilter) ([]driver.AlarmInfo, error) {
	if f.Namespace == "" {
		return nil, refuse(reasonMissingParameter, "The parameter Namespace is required.")
	}

	if f.MetricName == "" {
		return nil, refuse(reasonMissingParameter, "The parameter MetricName is required.")
	}

	alarms, err := m.DescribeAlarms(ctx, nil)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AlarmInfo, 0, len(alarms))

	for i := range alarms {
		if alarmOnMetric(&alarms[i], f) {
			out = append(out, alarms[i])
		}
	}

	slices.SortStableFunc(out, func(a, b driver.AlarmInfo) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

func alarmOnMetric(a *driver.AlarmInfo, f *driver.AlarmMetricFilter) bool {
	return a.Namespace == f.Namespace && a.MetricName == f.MetricName &&
		(f.Period == 0 || a.Period == f.Period) &&
		optionalMatch(f.Statistic, a.Statistic) &&
		optionalMatch(f.ExtendedStatistic, a.ExtendedStatistic) &&
		optionalMatch(f.Unit, a.Unit) &&
		maps.Equal(a.Dimensions, f.Dimensions)
}

// optionalMatch reports whether have matches an optional filter.
func optionalMatch(want, have string) bool { return want == "" || want == have }
