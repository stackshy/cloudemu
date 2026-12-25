package cloudwatch

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestWidgetDefaultWindowUsesClock: relative widget times count back from the
// provider clock (newTestMock's FakeClock).
func TestWidgetDefaultWindowUsesClock(t *testing.T) {
	m := newTestMock()
	widgetNow := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name, start, end string
		from, to         time.Time
	}{
		{"default", "", "", widgetNow.Add(-3 * time.Hour), widgetNow},
		{"relative", "-P1D", "PT1H", widgetNow.Add(-24 * time.Hour), widgetNow.Add(-time.Hour)},
		{"absolute", "2024-12-31T00:00:00Z", "", time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC), widgetNow},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to, err := m.WidgetRange(c.start, c.end)
			requireNoError(t, err)

			if !from.Equal(c.from) || !to.Equal(c.to) {
				t.Fatalf("WidgetRange(%q, %q) = %v..%v, want %v..%v", c.start, c.end, from, to, c.from, c.to)
			}
		})
	}
}

func TestWidgetRangeErrors(t *testing.T) {
	m := newTestMock()

	for _, c := range [][2]string{{"yesterday", ""}, {"P", ""}, {"PT", ""}, {"-PT1H", "-PT2H"}} {
		if _, _, err := m.WidgetRange(c[0], c[1]); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("WidgetRange(%q, %q) err = %v, want InvalidArgument", c[0], c[1], err)
		}
	}
}

// TestPutMetricDataDefaultTimestampUsesClock: a datum without a timestamp gets
// the receive time on the provider clock.
func TestPutMetricDataDefaultTimestampUsesClock(t *testing.T) {
	widgetNow := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(widgetNow)
	m := New(config.NewOptions(config.WithClock(fc)))
	ctx := context.Background()

	requireNoError(t, m.PutMetricData(ctx, []driver.MetricDatum{{Namespace: "App", MetricName: "Hits", Value: 1}}))

	res, err := m.GetMetricData(ctx, driver.GetMetricInput{
		Namespace: "App", MetricName: "Hits", Stat: "Sum", Period: 60,
		StartTime: widgetNow.Add(-time.Minute), EndTime: widgetNow.Add(time.Minute),
	})
	requireNoError(t, err)

	if len(res.Timestamps) != 1 || !res.Timestamps[0].Equal(widgetNow) {
		t.Fatalf("timestamps = %v, want [%v]", res.Timestamps, widgetNow)
	}
}
