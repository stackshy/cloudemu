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

// bucketBounds lists the finite bucket boundaries of BucketOptions.
func bucketBounds(o map[string]any) []float64 {
	var out []float64

	if e := obj(o, "explicitBuckets"); e != nil {
		for _, b := range list(e, "bounds") {
			out = append(out, asFloat(b))
		}

		return out
	}

	if l := obj(o, "linearBuckets"); l != nil {
		for i := range int(asFloat(l["numFiniteBuckets"])) + 1 {
			out = append(out, asFloat(l["offset"])+asFloat(l["width"])*float64(i))
		}

		return out
	}

	if x := obj(o, "exponentialBuckets"); x != nil {
		for i := range int(asFloat(x["numFiniteBuckets"])) + 1 {
			out = append(out, asFloat(x["scale"])*math.Pow(asFloat(x["growthFactor"]), float64(i)))
		}
	}

	return out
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
