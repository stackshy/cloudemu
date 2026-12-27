package metricstore

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	testNS     = "App"
	testMetric = "Latency"
)

func testStart() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func newTestStore(p Policy) (*Store, *config.FakeClock) {
	fc := config.NewFakeClock(testStart())

	return New(fc, p), fc
}

func value(at time.Time, v float64) *driver.MetricDatum {
	return &driver.MetricDatum{Namespace: testNS, MetricName: testMetric, Value: v, Timestamp: at}
}

func testKey() SeriesKey { return KeyOf(testNS, testMetric, nil) }

// buckets counts the buckets the store holds.
func buckets(s *Store) int {
	n := 0

	for _, ser := range s.Freeze() {
		n += len(ser.Points)
	}

	return n
}

// A datapoint stays readable at the resolution of its age, on both sides of
// every tier edge, whether or not anything compacted the store in between.
func TestRetentionTiers(t *testing.T) {
	// The fake clock starts on a whole hour, so a bucket is as old as its datum.
	tests := []struct {
		age      time.Duration
		readable []time.Duration
		gone     []time.Duration
	}{
		{3 * time.Hour, []time.Duration{time.Second, time.Minute}, nil},
		{3*time.Hour + time.Second, []time.Duration{time.Minute}, []time.Duration{time.Second, 30 * time.Second}},
		{15 * day, []time.Duration{time.Minute}, []time.Duration{time.Second}},
		{15*day + time.Second, []time.Duration{5 * time.Minute, time.Hour}, []time.Duration{time.Minute}},
		{63 * day, []time.Duration{5 * time.Minute}, []time.Duration{time.Minute}},
		{63*day + time.Second, []time.Duration{time.Hour, 24 * time.Hour}, []time.Duration{5 * time.Minute}},
		{455 * day, []time.Duration{time.Hour}, []time.Duration{5 * time.Minute}},
		{455*day + time.Second, nil, []time.Duration{time.Hour, 24 * time.Hour}},
	}

	for _, tc := range tests {
		for _, compact := range []bool{false, true} {
			s, fc := newTestStore(CloudWatchPolicy())
			s.Put(value(testStart(), 7), OriginAPI)
			fc.Advance(tc.age)

			if compact {
				s.Compact(fc.Now())
			}

			read := func(period time.Duration) int { return len(s.Query(testKey(), time.Time{}, fc.Now(), period)) }

			for _, p := range tc.readable {
				if got := read(p); got != 1 {
					t.Errorf("age %v, period %v, compacted %v: %d datapoints, want 1", tc.age, p, compact, got)
				}
			}

			for _, p := range tc.gone {
				if got := read(p); got != 0 {
					t.Errorf("age %v, period %v, compacted %v: %d datapoints, want 0", tc.age, p, compact, got)
				}
			}
		}
	}
}

// Ten minutes of one-minute data roll up into two five-minute buckets with the
// same statistics.
func TestRollUpKeepsStatistics(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	for i := range 10 {
		s.Put(value(testStart().Add(time.Duration(i)*time.Minute), float64(i)), OriginAPI)
	}

	fc.Advance(16 * day)

	got := s.Query(testKey(), testStart(), fc.Now(), 5*time.Minute)
	if len(got) != 2 {
		t.Fatalf("%d buckets, want 2", len(got))
	}

	want := []driver.StatisticSet{{SampleCount: 5, Sum: 10, Minimum: 0, Maximum: 4}, {SampleCount: 5, Sum: 35, Minimum: 5, Maximum: 9}}
	for i, w := range want {
		if *got[i].StatisticValues != w || !got[i].Timestamp.Equal(testStart().Add(time.Duration(i)*5*time.Minute)) {
			t.Errorf("bucket %d = %+v at %v, want %+v", i, *got[i].StatisticValues, got[i].Timestamp, w)
		}
	}

	if p, ok := alarmeval.StatValue(got, "p50"); !ok || p != 4 {
		t.Errorf("p50 after the roll-up = %v %v, want 4", p, ok)
	}
}

// Data written late goes to the tier of its age, and data past the retention
// creates no series.
func TestPutLateData(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())
	s.Put(value(testStart(), 1), OriginAPI)
	s.Put(value(testStart().Add(-20*day), 2), OriginAPI)
	s.Put(value(testStart().Add(-time.Hour), 3), OriginAPI)

	if got := s.Query(testKey(), time.Time{}, fc.Now().Add(time.Second), 5*time.Minute); len(got) != 3 ||
		got[0].Value != 2 || got[1].Value != 3 || got[2].Value != 1 {
		t.Fatalf("late data is not in time order: %+v", got)
	}

	old := value(testStart().Add(-456*day), 1)
	old.MetricName = "Old"
	s.Put(old, OriginAPI)

	if got := s.Match(testNS, "Old", nil); len(got) != 0 {
		t.Fatalf("data past the retention made a series: %+v", got)
	}
}

// Units of one period stay apart.
func TestUnitsStayApart(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	for _, unit := range []string{"Bytes", "Count", "Bytes"} {
		d := value(testStart(), 1)
		d.Unit = unit
		s.Put(d, OriginAPI)
	}

	got := s.Query(testKey(), testStart(), fc.Now().Add(time.Second), time.Minute)
	if len(got) != 2 || got[0].Unit != "Bytes" || got[0].StatisticValues.SampleCount != 2 || got[1].Unit != "Count" {
		t.Fatalf("buckets by unit = %+v", got)
	}
}

// A tier without a resolution keeps each timestamp as written.
func TestRawTier(t *testing.T) {
	s, fc := newTestStore(Policy{Tiers: []Tier{{MaxAge: time.Hour}}, MaxValuesPerBucket: 10, MaxSeries: 10})
	at := testStart().Add(1500 * time.Microsecond)
	s.Put(value(at, 1), OriginAPI)
	s.Put(value(at.Add(time.Microsecond), 2), OriginAPI)

	got := s.Query(testKey(), at, fc.Now().Add(time.Second), 0)
	if len(got) != 2 || !got[0].Timestamp.Equal(at) {
		t.Fatalf("raw points = %+v", got)
	}

	fc.Advance(2 * time.Hour)

	if !s.Compact(fc.Now()) || len(s.Match("", "", nil)) != 0 {
		t.Fatal("raw points outlive their tier")
	}
}

// Beyond MaxValuesPerBucket distinct values the closest two count as one:
// the percentiles are close, and every other statistic is exact.
func TestValueCap(t *testing.T) {
	p := CloudWatchPolicy()
	p.MaxValuesPerBucket = 100
	s, fc := newTestStore(p)

	const n = 1_000

	sum := 0.0

	for i := range n {
		v := float64((i*617)%n) + 0.5
		sum += v
		s.Put(value(testStart(), v), OriginAPI)
	}

	got := s.Query(testKey(), testStart(), fc.Now().Add(time.Second), time.Minute)
	if len(got) != 1 || len(got[0].Values) != 100 {
		t.Fatalf("want one bucket of 100 values, got %d buckets", len(got))
	}

	if st := *got[0].StatisticValues; st != (driver.StatisticSet{SampleCount: n, Sum: sum, Minimum: 0.5, Maximum: n - 0.5}) {
		t.Errorf("statistics are not exact: %+v", st)
	}

	if p50, ok := alarmeval.StatValue(got, "p50"); !ok || math.Abs(p50-n/2) > n/20 {
		t.Errorf("p50 = %v %v, want about %d", p50, ok, n/2)
	}
}

// The percentiles follow the values that come after a bucket is full, such as
// slow requests at the end of a minute.
func TestValueCapFollowsLaterValues(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	const n = 8_000

	for i := range n {
		s.Put(value(testStart(), 1+float64(i)/1_000), OriginAPI)
	}

	got := s.Query(testKey(), testStart(), fc.Now().Add(time.Second), time.Minute)
	if len(got) != 1 || len(got[0].Values) != maxValuesPerBucket {
		t.Fatalf("want one bucket of %d values, got %d buckets", maxValuesPerBucket, len(got))
	}

	for stat, want := range map[string]float64{"p50": 5, "p90": 8.2, "p99": 8.92} {
		if p, ok := alarmeval.StatValue(got, stat); !ok || math.Abs(p-want) > want/100 {
			t.Errorf("%s = %v %v, want %v within 1%%", stat, p, ok, want)
		}
	}
}

// A put costs the same with ten datapoints behind it and with 100,000.
func TestPutAllocsAreConstant(t *testing.T) {
	const maxAllocs = 10

	for _, points := range []int{10, 100_000} {
		s, fc := newTestStore(CloudWatchPolicy())

		for range points {
			fc.Advance(time.Second)
			s.Put(value(fc.Now(), 1), OriginAPI)
		}

		got := testing.AllocsPerRun(1_000, func() {
			fc.Advance(time.Second)
			s.Put(value(fc.Now(), 1), OriginAPI)
		})
		if got > maxAllocs {
			t.Errorf("Put after %d datapoints allocates %v times, want at most %d", points, got, maxAllocs)
		}
	}
}

// A series that is written every second for a day holds the seconds of the last
// three hours and the minutes before.
func TestSeriesSizeIsBounded(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	for range 24 * 60 * 60 {
		fc.Advance(time.Second)
		s.Put(value(fc.Now(), 1), OriginAPI)
	}

	if got, most := buckets(s), 3*60*60+21*60+2; got > most {
		t.Fatalf("%d buckets after a day, want at most %d", got, most)
	}
}

// At the series cap a new series of the emulator's own metrics is dropped with
// one log line, and a series written through the API is kept.
func TestSeriesCap(t *testing.T) {
	var log bytes.Buffer

	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	p := CloudWatchPolicy()
	p.MaxSeries = 3
	s, _ := newTestStore(p)

	put := func(id int, origin Origin) {
		d := value(testStart(), 1)
		d.Dimensions = map[string]string{"id": strconv.Itoa(id)}
		s.Put(d, origin)
	}

	for id := range 5 {
		put(id, OriginInternal)
	}

	put(100, OriginAPI)
	put(101, OriginAPI)
	put(0, OriginInternal) // a series that exists still takes data

	if got := s.Match("", "", nil); len(got) != 5 {
		t.Errorf("%d series, want the 3 internal ones under the cap and 2 from the API", len(got))
	}

	got := s.Query(KeyOf(testNS, testMetric, map[string]string{"id": "0"}), testStart(), testStart().Add(time.Second), time.Minute)
	if len(got) != 1 || got[0].StatisticValues.SampleCount != 2 {
		t.Errorf("an existing series at the cap = %+v, want 2 samples", got)
	}

	if n := strings.Count(log.String(), "metric store is full"); n != 1 {
		t.Errorf("%d log lines, want 1:\n%s", n, log.String())
	}
}

func TestMatch(t *testing.T) {
	s, _ := newTestStore(CloudWatchPolicy())

	for _, d := range []driver.MetricDatum{
		{Namespace: "B", MetricName: "m"},
		{Namespace: "A", MetricName: "m", Dimensions: map[string]string{"x": "1", "y": "2"}},
		{Namespace: "A", MetricName: "m", Dimensions: map[string]string{"x": "1"}},
		{Namespace: "A", MetricName: "n", Dimensions: map[string]string{"x": "2"}},
	} {
		d.Timestamp = testStart()
		s.Put(&d, OriginAPI)
	}

	for _, tc := range []struct {
		ns, name string
		dims     map[string]string
		want     int
	}{
		{"", "", nil, 4}, {"A", "", nil, 3}, {"A", "m", nil, 2}, {"", "m", nil, 3},
		{"A", "", map[string]string{"x": "1"}, 2}, {"A", "m", map[string]string{"x": "1", "y": "2"}, 1},
		{"A", "", map[string]string{"z": ""}, 0}, {"C", "", nil, 0},
	} {
		if got := s.Match(tc.ns, tc.name, tc.dims); len(got) != tc.want {
			t.Errorf("Match(%q, %q, %v) = %d series, want %d", tc.ns, tc.name, tc.dims, len(got), tc.want)
		}
	}

	all := s.Match("", "", nil)
	if all[0].Key.Namespace != "A" || all[3].Key.Namespace != "B" {
		t.Errorf("series are not sorted: %+v", all)
	}

	all[1].Dimensions["x"] = "changed"

	if got := s.Match("A", "m", map[string]string{"x": "1"}); len(got) != 2 {
		t.Error("a caller can change the dimensions of a stored series")
	}
}

// Dimensions that would read alike joined with '=' and ';' are two series.
func TestCanonicalDimsAreUnambiguous(t *testing.T) {
	a := KeyOf("n", "m", map[string]string{"a": "1;b=2"})
	b := KeyOf("n", "m", map[string]string{"a": "1", "b": "2"})

	if a == b {
		t.Fatal("two dimension sets share a key")
	}
}

// Compact drops the data of a series nothing writes to, and then the series.
func TestCompactIdleSeries(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())
	s.Put(value(testStart(), 1), OriginAPI)

	gen := s.Generation()

	if s.Compact(fc.Now()) || s.Generation() != gen {
		t.Error("Compact of fresh data reports a change")
	}

	fc.Advance(456 * day)

	if !s.Compact(fc.Now()) || s.Generation() == gen {
		t.Error("Compact of data past its retention reports no change")
	}

	if len(s.series) != 0 {
		t.Errorf("the idle series is still there: %d series", len(s.series))
	}
}

// Every write moves the generation and a read does not.
func TestGenerationMovesOnPut(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	last := s.Generation()

	for range 3 {
		s.Put(value(testStart(), 1), OriginAPI)

		if s.Generation() <= last {
			t.Fatal("a put left the generation alone")
		}

		last = s.Generation()
	}

	s.Query(testKey(), testStart(), fc.Now(), time.Minute)
	s.Match("", "", nil)

	if s.Generation() != last {
		t.Fatal("a read moved the generation")
	}
}

// Query rolls the last data of a series out, and the series goes away with the
// next Match. Both change what a snapshot holds.
func TestGenerationMovesWhenSeriesGoes(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())
	s.Put(value(testStart(), 1), OriginAPI)
	fc.Advance(456 * day)

	s.Query(testKey(), testStart(), fc.Now(), time.Minute)

	gen := s.Generation()
	s.Match("", "", nil)

	if len(s.series) != 0 || s.Generation() == gen {
		t.Errorf("%d series, and the generation moved from %d to %d", len(s.series), gen, s.Generation())
	}
}

// A restored store answers every query like the one it was taken from, encodes
// to the same bytes, and applies the retention of its own time.
// encode returns the store as a service saves it.
func encode(s *Store) ([]byte, error) { return json.Marshal(s.Freeze()) }

func decodeInto(s *Store, raw []byte) error {
	var saved Saved
	if err := json.Unmarshal(raw, &saved); err != nil {
		return err
	}

	return s.Restore(saved)
}

func TestSnapshotRoundTrip(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	for i, d := range []driver.MetricDatum{
		{Value: 0},
		{Values: []float64{3, 1, 2}, Counts: []float64{1, 4, 1}},
		{StatisticValues: &driver.StatisticSet{SampleCount: 4, Sum: 100, Minimum: 10, Maximum: 40}},
		{StatisticValues: &driver.StatisticSet{SampleCount: 4, Sum: 40, Minimum: 10, Maximum: 10}},
	} {
		d.Namespace, d.MetricName, d.Unit = testNS, testMetric, "Count"
		d.Dimensions = map[string]string{"id": strconv.Itoa(i)}
		d.Timestamp = testStart().Add(time.Duration(i) * time.Hour)
		s.Put(&d, OriginAPI)
	}

	fc.Advance(5 * time.Hour)

	raw, err := encode(s)
	if err != nil {
		t.Fatal(err)
	}

	back := New(fc, CloudWatchPolicy())
	if err := decodeInto(back, raw); err != nil {
		t.Fatal(err)
	}

	again, err := encode(back)
	if err != nil {
		t.Fatal(err)
	}

	// Two series were rolled up by the restore, which reads them at the new time.
	s.Compact(fc.Now())

	if raw, err = encode(s); err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("restored store differs (%v):\n%s\n%s", err, raw, again)
	}

	for i := range 4 {
		k := KeyOf(testNS, testMetric, map[string]string{"id": strconv.Itoa(i)})

		for _, stat := range []string{"Sum", "Average", "Minimum", "Maximum", "SampleCount", "p90"} {
			want, wantOK := alarmeval.StatValue(s.Query(k, time.Time{}, fc.Now(), time.Hour), stat)
			got, gotOK := alarmeval.StatValue(back.Query(k, time.Time{}, fc.Now(), time.Hour), stat)

			if got != want || gotOK != wantOK {
				t.Errorf("series %d %s = %v %v after the restore, want %v %v", i, stat, got, gotOK, want, wantOK)
			}
		}
	}

	fc.Advance(500 * day)

	late := New(fc, CloudWatchPolicy())
	if err := decodeInto(late, raw); err != nil {
		t.Fatal(err)
	}

	if got := late.Match("", "", nil); len(got) != 0 {
		t.Errorf("a restore after the retention keeps %d series", len(got))
	}
}

func TestRestoreRefusesBadPoints(t *testing.T) {
	s, _ := newTestStore(CloudWatchPolicy())
	s.Put(value(testStart(), 1), OriginAPI)

	for _, raw := range []string{`{}`, `[{"points":[{"values":[1,2],"counts":[1]}]}]`} {
		if err := decodeInto(s, []byte(raw)); err == nil {
			t.Errorf("restore of %s succeeded", raw)
		}
	}

	if len(s.Match("", "", nil)) != 1 {
		t.Error("a refused restore changed the store")
	}
}

func TestCheckCloudWatchPut(t *testing.T) {
	dims := func(n int) map[string]string {
		out := map[string]string{}
		for i := range n {
			out[strconv.Itoa(i)] = "v"
		}

		return out
	}

	limit := math.Ldexp(1, 360)

	tests := []struct {
		name string
		data []driver.MetricDatum
		want string
	}{
		{"1000 entries", make([]driver.MetricDatum, 1_000), ""},
		{"1001 entries", make([]driver.MetricDatum, 1_001), "The collection MetricData must not have a size greater than 1000."},
		{"30 dimensions", []driver.MetricDatum{{Dimensions: dims(30)}}, ""},
		{"31 dimensions", []driver.MetricDatum{{}, {Dimensions: dims(31)}}, "MetricData.member.2.Dimensions must not have a size greater than 30."},
		{"largest value", []driver.MetricDatum{{Value: -limit}, {Values: []float64{limit}}}, ""},
		{"NaN", []driver.MetricDatum{{Value: math.NaN()}}, "MetricData.member.1"},
		{"infinity", []driver.MetricDatum{{Values: []float64{1, math.Inf(1)}}}, "MetricData.member.1"},
		{"count", []driver.MetricDatum{{Values: []float64{1}, Counts: []float64{math.NaN()}}}, "MetricData.member.1"},
		{"set", []driver.MetricDatum{{StatisticValues: &driver.StatisticSet{Sum: 2 * limit}}}, "MetricData.member.1"},
	}

	for _, tc := range tests {
		err := CheckCloudWatchPut(tc.data)

		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (!errors.IsInvalidArgument(err) || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: %v, want InvalidArgument with %q", tc.name, err, tc.want)
		}
	}
}

// Watchers finds the alarms on a metric and keeps nothing of removed ones.
func TestWatchers(t *testing.T) {
	s, _ := newTestStore(CloudWatchPolicy())
	a, b := Metric{Namespace: "n", Name: "a"}, Metric{Namespace: "n", Name: "b"}

	names := func(ms ...Metric) string {
		set := map[Metric]bool{}
		for _, m := range ms {
			set[m] = true
		}

		return strings.Join(s.Watchers(set), ",")
	}

	s.Watch("two", []Metric{a, b, a})
	s.Watch("one", []Metric{a})

	if got := names(a) + " " + names(b) + " " + names(a, b); got != "one,two two one,two" {
		t.Fatalf("alarms = %q", got)
	}

	s.Unwatch("two", []Metric{a, b, a})
	s.Watch("two", []Metric{b})
	s.Unwatch("one", []Metric{a})
	s.Unwatch("missing", []Metric{a})

	if got := names(a) + "|" + names(b); got != "|two" {
		t.Fatalf("alarms after an update and a delete = %q", got)
	}

	if s.Unwatch("two", []Metric{b}); len(s.watchers) != 0 {
		t.Fatalf("the store keeps removed alarms: %+v", s.watchers)
	}
}
