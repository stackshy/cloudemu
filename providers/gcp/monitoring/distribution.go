package monitoring

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	fieldCount   = "count"
	fieldMean    = "mean"
	fieldSquares = "sumOfSquaredDeviation"
	fieldOptions = "bucketOptions"
	fieldBuckets = "bucketCounts"

	kindExplicit    = "explicitBuckets"
	kindLinear      = "linearBuckets"
	kindExponential = "exponentialBuckets"
	fieldNumFinite  = "numFiniteBuckets"
	fieldBounds     = "bounds"
	fieldWidth      = "width"
	fieldGrowth     = "growthFactor"
	fieldScale      = "scale"

	// maxBuckets is the documented quota of histogram buckets per custom
	// distribution metric, counting the underflow and overflow buckets.
	maxBuckets       = 200
	outerBuckets     = 2
	maxFiniteBuckets = maxBuckets - outerBuckets
)

// histogram is a parsed Distribution. Bucket 0 is the underflow bucket and the
// bucket after the last bound is the overflow bucket.
type histogram struct {
	count, mean, squares float64
	options              map[string]any
	bounds               []float64
	buckets              []float64
}

// asFloat reads a number that proto3 JSON may carry as a number or a string.
func asFloat(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()

		return f
	case string:
		f, _ := strconv.ParseFloat(n, 64)

		return f
	case float64:
		return n
	default:
		return 0
	}
}

func parseHistogram(d map[string]any) histogram {
	h := histogram{
		count: asFloat(d[fieldCount]), mean: asFloat(d[fieldMean]), squares: asFloat(d[fieldSquares]),
		options: obj(d, fieldOptions), bounds: bucketBounds(obj(d, fieldOptions)),
	}

	for _, c := range list(d, fieldBuckets) {
		h.buckets = append(h.buckets, asFloat(c))
	}

	return h
}

// numFinite reads numFiniteBuckets, never above the bucket limit, so it is
// safe to allocate by.
func numFinite(o map[string]any) int {
	return int(max(0, min(asFloat(o[fieldNumFinite]), maxFiniteBuckets)))
}

// bucketBounds lists the finite bucket boundaries of BucketOptions.
func bucketBounds(o map[string]any) []float64 {
	var out []float64

	if e := obj(o, kindExplicit); e != nil {
		for _, b := range list(e, fieldBounds) {
			out = append(out, asFloat(b))
		}

		return out
	}

	if l := obj(o, kindLinear); l != nil {
		for i := range numFinite(l) + 1 {
			out = append(out, asFloat(l["offset"])+asFloat(l[fieldWidth])*float64(i))
		}

		return out
	}

	if x := obj(o, kindExponential); x != nil {
		for i := range numFinite(x) + 1 {
			out = append(out, asFloat(x[fieldScale])*math.Pow(asFloat(x[fieldGrowth]), float64(i)))
		}
	}

	return out
}

func badDistribution(format string, args ...any) error {
	return invalidField("points.value.distribution_value", format, args...)
}

// checkDistribution validates a written Distribution.
func checkDistribution(d map[string]any) error {
	count := asFloat(d[fieldCount])
	if count < 0 {
		return badDistribution("count must not be negative.")
	}

	if count == 0 && (asFloat(d[fieldMean]) != 0 || asFloat(d[fieldSquares]) != 0) {
		return badDistribution("mean and sumOfSquaredDeviation must be zero when count is zero.")
	}

	buckets := 0

	if o := obj(d, fieldOptions); o != nil {
		var err error
		if buckets, err = checkBucketOptions(o); err != nil {
			return err
		}

		if slices.ContainsFunc(bucketBounds(o), func(b float64) bool { return math.IsInf(b, 0) }) {
			return badDistribution("the bucket bounds must be finite.")
		}
	}

	return checkBucketCounts(list(d, fieldBuckets), buckets, count)
}

func checkBucketCounts(counts []any, buckets int, count float64) error {
	if len(counts) == 0 {
		return nil
	}

	if len(counts) > buckets {
		return badDistribution("%d bucketCounts for %d buckets.", len(counts), buckets)
	}

	total := 0.0

	for _, c := range counts {
		n := asFloat(c)
		if n < 0 {
			return badDistribution("bucketCounts must not be negative.")
		}

		total += n
	}

	if total != count {
		return badDistribution("count must equal the sum of bucketCounts.")
	}

	return nil
}

// checkBucketOptions returns the number of buckets the options define.
func checkBucketOptions(o map[string]any) (int, error) {
	explicit, linear, exponential := obj(o, kindExplicit), obj(o, kindLinear), obj(o, kindExponential)
	set := 0

	for _, kind := range []map[string]any{explicit, linear, exponential} {
		if kind != nil {
			set++
		}
	}

	switch {
	case set != 1:
		return 0, badDistribution("exactly one kind of bucketOptions must be set.")
	case explicit != nil:
		return checkExplicit(list(explicit, fieldBounds))
	case linear != nil:
		return checkFinite(linear, asFloat(linear[fieldWidth]) > 0, "width must be greater than 0.")
	default:
		ok := asFloat(exponential[fieldGrowth]) > 1 && asFloat(exponential[fieldScale]) > 0

		return checkFinite(exponential, ok, "growthFactor must be greater than 1 and scale greater than 0.")
	}
}

func checkExplicit(bounds []any) (int, error) {
	if len(bounds) == 0 || len(bounds) >= maxBuckets {
		return 0, badDistribution("bounds needs 1 to %d values.", maxBuckets-1)
	}

	for i := 1; i < len(bounds); i++ {
		if asFloat(bounds[i]) <= asFloat(bounds[i-1]) {
			return 0, badDistribution("bounds must be increasing.")
		}
	}

	return len(bounds) + 1, nil
}

func checkFinite(o map[string]any, ok bool, rule string) (int, error) {
	n := asFloat(o[fieldNumFinite])
	if n < 1 || n > maxFiniteBuckets {
		return 0, badDistribution("numFiniteBuckets must be between 1 and %d.", maxFiniteBuckets)
	}

	if !ok {
		return 0, badDistribution("%s", rule)
	}

	return int(n) + outerBuckets, nil
}

func (h *histogram) bucket(i int) float64 {
	if i < len(h.buckets) {
		return h.buckets[i]
	}

	return 0
}

// add merges o into h.
func (h *histogram) add(o *histogram) error {
	if !slices.Equal(h.bounds, o.bounds) {
		return cerrors.Newf(cerrors.InvalidArgument, "Distributions with different bucket options cannot be combined.")
	}

	total := h.count + o.count
	if total > 0 {
		delta := o.mean - h.mean
		h.squares += o.squares + delta*delta*h.count*o.count/total
		h.mean += delta * o.count / total
	}

	h.count = total

	for i := range max(len(h.buckets), len(o.buckets)) {
		if i >= len(h.buckets) {
			h.buckets = append(h.buckets, 0)
		}

		h.buckets[i] += o.bucket(i)
	}

	return nil
}

// distributionSince is the growth of a cumulative distribution since prev, or
// cur itself when it was reset.
func distributionSince(cur, prev map[string]any) map[string]any {
	c, p := parseHistogram(cur), parseHistogram(prev)
	count := c.count - p.count

	if count < 0 || !slices.Equal(c.bounds, p.bounds) {
		return cur
	}

	out := histogram{count: count, options: c.options, bounds: c.bounds}

	for i := range max(len(c.buckets), len(p.buckets)) {
		n := c.bucket(i) - p.bucket(i)
		if n < 0 {
			return cur
		}

		out.buckets = append(out.buckets, n)
	}

	if count > 0 {
		out.mean = (c.count*c.mean - p.count*p.mean) / count
		delta := out.mean - p.mean
		out.squares = max(0, c.squares-p.squares-delta*delta*p.count*count/c.count)
	}

	return out.doc()
}

func (h *histogram) doc() map[string]any {
	buckets := make([]any, len(h.buckets))
	for i, n := range h.buckets {
		buckets[i] = strconv.FormatInt(int64(n), 10)
	}

	return map[string]any{
		fieldCount: strconv.FormatInt(int64(h.count), 10), fieldMean: h.mean, fieldSquares: h.squares,
		fieldOptions: h.options, fieldBuckets: buckets,
	}
}

// percentile interpolates linearly inside the bucket holding the rank. The
// open-ended buckets report their single bound.
func (h *histogram) percentile(p float64) float64 {
	if len(h.bounds) == 0 {
		return h.mean
	}

	rank, seen := p*h.count, 0.0
	last := len(h.bounds) - 1

	for i, n := range h.buckets {
		if n == 0 || seen+n < rank {
			seen += n

			continue
		}

		switch {
		case i == 0:
			return h.bounds[0]
		case i > last:
			return h.bounds[last]
		default:
			return h.bounds[i-1] + (h.bounds[i]-h.bounds[i-1])*(rank-seen)/n
		}
	}

	return h.bounds[last]
}

func percentileRank(fn string) (float64, bool) {
	p, ok := map[string]float64{fnP99: 0.99, fnP95: 0.95, fnP50: 0.5, fnP05: 0.05}[fn]

	return p, ok
}

// combineDistributions merges distributions for a sum, or reads a percentile,
// mean or series count from them.
func combineDistributions(fn string, values []driver.GCPValue) (driver.GCPValue, error) {
	if fn == fnCount {
		return typedNumber(float64(len(values)), typeInt64), nil
	}

	merged := parseHistogram(values[0].Distribution)

	for _, v := range values[1:] {
		next := parseHistogram(v.Distribution)
		if err := merged.add(&next); err != nil {
			return driver.GCPValue{}, err
		}
	}

	if rank, ok := percentileRank(fn); ok {
		return typedNumber(merged.percentile(rank), typeDouble), nil
	}

	switch fn {
	case fnSum:
		return driver.GCPValue{Distribution: merged.doc()}, nil
	case fnMean:
		return typedNumber(merged.mean, typeDouble), nil
	default:
		return driver.GCPValue{}, cerrors.Newf(cerrors.InvalidArgument,
			"The reducer %s%s cannot be applied to distribution values.", reducePrefix, fn)
	}
}
