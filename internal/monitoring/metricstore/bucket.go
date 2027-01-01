package metricstore

import (
	"math"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// weighted is a value with how often it was seen.
type weighted struct{ value, count float64 }

// bucket aggregates the datapoints of one series and unit in one period.
type bucket struct {
	at   time.Time
	unit string

	count, sum, min, max float64

	// values are the distinct values, ascending. It stays nil while min is the
	// only value the bucket has seen, which most buckets of a gauge are.
	values []weighted
	// opaque means a statistic set hid its values, so the bucket has none.
	opaque bool

	// typed is the newest point of a bucket whose points have a Cloud
	// Monitoring type. They are not aggregated: a string or a counter has no
	// sum, and the point keeps its own time.
	typed *driver.MetricDatum
}

// time is when the bucket starts, or the time of its typed point.
func (b *bucket) time() time.Time {
	if b.typed != nil {
		return b.typed.Timestamp
	}

	return b.at
}

// fold adds one datum, with the three forms PutMetricData takes.
func (b *bucket) fold(d *driver.MetricDatum, maxValues int) {
	switch s := d.StatisticValues; {
	case d.GCP != nil:
		b.merge(&bucket{typed: typedPoint(d)}, maxValues)
	case s != nil:
		b.foldSet(s, maxValues)
	case len(d.Values) > 0:
		for i, v := range d.Values {
			count := 1.0
			if i < len(d.Counts) {
				count = d.Counts[i]
			}

			b.observe(v, count, maxValues)
		}
	default:
		b.observe(d.Value, 1, maxValues)
	}
}

// typedPoint copies what a bucket keeps of a typed datum. Its names and
// dimensions are those of the series.
func typedPoint(d *driver.MetricDatum) *driver.MetricDatum {
	return &driver.MetricDatum{Timestamp: d.Timestamp, Unit: d.Unit, Value: d.Value, GCP: d.GCP}
}

// foldSet adds a statistic set. A set of equal values shows its value; any
// other set makes the bucket opaque.
func (b *bucket) foldSet(s *driver.StatisticSet, maxValues int) {
	set := bucket{count: s.SampleCount, sum: s.Sum, min: s.Minimum, max: s.Maximum, opaque: s.Minimum != s.Maximum}
	b.merge(&set, maxValues)
}

// observe adds count samples of v.
func (b *bucket) observe(v, count float64, maxValues int) {
	b.merge(&bucket{count: count, sum: v * count, min: v, max: v}, maxValues)
}

// merge adds the samples of o. An empty o changes nothing.
func (b *bucket) merge(o *bucket, maxValues int) {
	b.typed = newestTyped(b.typed, o.typed)

	if o.count <= 0 {
		return
	}

	switch {
	case b.count <= 0:
		b.values, b.opaque = slices.Clone(o.values), o.opaque
		b.min, b.max = o.min, o.max
	case b.opaque || o.opaque:
		b.values, b.opaque = nil, true
	case b.values == nil && o.values == nil && b.min == o.min:
		// Still one distinct value.
	default:
		b.addValues(o, maxValues)
	}

	b.min, b.max = min(b.min, o.min), max(b.max, o.max)
	b.count += o.count
	b.sum += o.sum
}

// newestTyped returns the typed point with the later timestamp, next on a tie.
func newestTyped(have, next *driver.MetricDatum) *driver.MetricDatum {
	if next == nil || (have != nil && next.Timestamp.Before(have.Timestamp)) {
		return have
	}

	return next
}

// addValues adds the distinct values of o. The caller has not added its
// statistics yet.
func (b *bucket) addValues(o *bucket, maxValues int) {
	if b.values == nil {
		b.values = []weighted{{value: b.min, count: b.count}}
	}

	if o.values == nil {
		b.addValue(weighted{value: o.min, count: o.count}, maxValues)

		return
	}

	for _, w := range o.values {
		b.addValue(w, maxValues)
	}
}

// addValue counts w under its value. A bucket that then holds more than
// maxValues joins the two closest ones, so it follows the values that come
// after it filled up.
func (b *bucket) addValue(w weighted, maxValues int) {
	i, found := slices.BinarySearchFunc(b.values, w.value, func(have weighted, v float64) int {
		switch {
		case have.value < v:
			return -1
		case have.value > v:
			return 1
		default:
			return 0
		}
	})

	if found {
		b.values[i].count += w.count

		return
	}

	b.values = slices.Insert(b.values, i, w)

	if len(b.values) > maxValues {
		b.joinClosest()
	}
}

// joinClosest counts the two values with the smallest relative distance as the
// one seen more often.
func (b *bucket) joinClosest() {
	closest, least := 0, math.Inf(1)

	for i := range len(b.values) - 1 {
		lo, hi := b.values[i].value, b.values[i+1].value
		if d := (hi - lo) / (math.Abs(lo) + math.Abs(hi)); d < least {
			closest, least = i, d
		}
	}

	lo, hi := b.values[closest], b.values[closest+1]
	if hi.count > lo.count {
		lo.value = hi.value
	}

	lo.count += hi.count
	b.values[closest+1] = lo
	b.values = slices.Delete(b.values, closest, closest+1)
}

// datum is the bucket as one datum: a plain value for a single sample, else
// the statistic set, with the values next to it when it does not show them.
func (b *bucket) datum() driver.MetricDatum {
	if b.typed != nil {
		return *b.typed
	}

	d := driver.MetricDatum{Timestamp: b.at, Unit: b.unit}

	if b.count == 1 && b.values == nil && !b.opaque && b.sum == b.min {
		d.Value = b.min

		return d
	}

	d.StatisticValues = &driver.StatisticSet{SampleCount: b.count, Sum: b.sum, Minimum: b.min, Maximum: b.max}

	if len(b.values) > 0 {
		d.Values, d.Counts = make([]float64, len(b.values)), make([]float64, len(b.values))
		for i, w := range b.values {
			d.Values[i], d.Counts[i] = w.value, w.count
		}
	}

	return d
}

// bucketOf is the inverse of datum.
func bucketOf(d *driver.MetricDatum) bucket {
	if d.GCP != nil {
		return bucket{typed: typedPoint(d)}
	}

	b := bucket{count: 1, sum: d.Value, min: d.Value, max: d.Value}

	if s := d.StatisticValues; s != nil {
		b = bucket{count: s.SampleCount, sum: s.Sum, min: s.Minimum, max: s.Maximum, opaque: s.Minimum != s.Maximum && len(d.Values) == 0}
		for i, v := range d.Values {
			b.values = append(b.values, weighted{value: v, count: d.Counts[i]})
		}
	}

	b.at, b.unit = d.Timestamp, d.Unit

	return b
}
