package metricstore

import (
	"math"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// FuzzStatistics puts datapoints of every form at any age, with compactions
// between them, and compares each period of an hour with the statistics of the
// raw datapoints. Three bytes are one datapoint: its form, its value and how
// far the clock moves.
func FuzzStatistics(f *testing.F) {
	f.Add([]byte{0, 1, 0, 1, 2, 3, 2, 9, 200, 0, 1, 90})
	f.Add([]byte{3, 5, 255, 0, 5, 255, 1, 7, 255, 2, 7, 255})
	f.Add([]byte{0, 0, 1, 4, 10, 1, 5, 3, 250})

	f.Fuzz(func(t *testing.T, in []byte) {
		const maxPuts = 200

		s, fc := newTestStore(CloudWatchPolicy())

		var raw []driver.MetricDatum

		for i := 0; i+2 < len(in) && i < 3*maxPuts; i += 3 {
			d := fuzzDatum(in[i], float64(in[i+1]))
			d.Namespace, d.MetricName, d.Timestamp = testNS, testMetric, fc.Now()

			s.Put(&d, OriginAPI)
			raw = append(raw, d)

			fc.Advance(time.Duration(in[i+2]) * time.Duration(in[i+2]) * time.Minute)

			if in[i]&8 != 0 {
				s.Compact(fc.Now())
			}
		}

		compareHours(t, s, fc.Now(), raw)
	})
}

func fuzzDatum(form byte, v float64) driver.MetricDatum {
	switch form % 4 {
	case 0:
		return driver.MetricDatum{Value: v}
	case 1:
		return driver.MetricDatum{Values: []float64{v, v + 1, v / 2}, Counts: []float64{2, 0}}
	case 2:
		return driver.MetricDatum{StatisticValues: &driver.StatisticSet{SampleCount: 3, Sum: 3 * v, Minimum: v, Maximum: v}}
	default:
		return driver.MetricDatum{StatisticValues: &driver.StatisticSet{SampleCount: 2, Sum: 2*v + 1, Minimum: v, Maximum: v + 1}}
	}
}

// compareHours checks every hour that is inside the retention.
func compareHours(t *testing.T, s *Store, now time.Time, raw []driver.MetricDatum) {
	t.Helper()

	byHour := map[time.Time][]driver.MetricDatum{}

	for _, d := range raw {
		hour := d.Timestamp.Truncate(time.Hour)
		if now.Sub(hour) <= 455*day {
			byHour[hour] = append(byHour[hour], d)
		}
	}

	for hour, want := range byHour {
		got := s.Query(testKey(), hour, hour.Add(time.Hour), time.Hour)

		for _, stat := range []string{"SampleCount", "Sum", "Minimum", "Maximum", "Average", "p50", "p99", "tm90"} {
			w, wOK := alarmeval.StatValue(want, stat)
			g, gOK := alarmeval.StatValue(got, stat)

			if wOK != gOK || math.Abs(w-g) > 1e-9*math.Max(1, math.Abs(w)) {
				t.Fatalf("%s of %v = %v %v, want %v %v", stat, hour, g, gOK, w, wOK)
			}
		}
	}
}
