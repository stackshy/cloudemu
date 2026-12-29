// Package metricstore holds the metric series of a monitoring provider. A
// series is kept as buckets of statistics whose resolution gets coarser with
// age and which end at the cloud's retention, so a series has a bounded size
// however much data is put. The provider owns alarms, wire shapes and errors.
package metricstore

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Origin says who writes a datum.
type Origin int

const (
	// OriginAPI is a write through the cloud's metric API.
	OriginAPI Origin = iota
	// OriginInternal is a metric another emulated service sends by itself.
	OriginInternal
)

// Metric names a metric without its dimensions.
type Metric struct{ Namespace, Name string }

// SeriesKey names one series. Dims is canonical; use KeyOf.
type SeriesKey struct{ Namespace, Name, Dims string }

// KeyOf is the key of the series with exactly these dimensions.
func KeyOf(namespace, name string, dims map[string]string) SeriesKey {
	return SeriesKey{Namespace: namespace, Name: name, Dims: canonicalDims(dims)}
}

// Series describes one stored series.
type Series struct {
	Key        SeriesKey
	Dimensions map[string]string
	// Received is when data was last put.
	Received time.Time
	// Newest is the time of the newest datapoint and Unit its unit.
	Newest time.Time
	Unit   string
}

// Store holds series under one policy. It is safe for concurrent use.
type Store struct {
	clock  config.Clock
	policy Policy

	mu     sync.Mutex
	series map[SeriesKey]*series
	gen    uint64
	// watchers are the names of the alarms on each metric. The owner of the
	// alarms saves them, so a snapshot of the store leaves this out.
	watchers map[Metric]map[string]struct{}
}

// series is one series: its buckets per policy tier, oldest first. A bucket of
// one tier is older than every bucket of the tier before it.
type series struct {
	dims     map[string]string
	received time.Time
	rules    []Tier
	tiers    []tier
}

// tier is the buckets of one resolution, sorted by start.
type tier []bucket

// New returns an empty store.
func New(clock config.Clock, p Policy) *Store {
	return &Store{clock: clock, policy: p, series: map[SeriesKey]*series{}, watchers: map[Metric]map[string]struct{}{}}
}

// Put adds a datum to its bucket. Data past the retention is dropped, and so
// is a new series of OriginInternal once the store holds MaxSeries.
func (s *Store) Put(d *driver.MetricDatum, origin Origin) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.putLocked(d, origin)
}

func (s *Store) putLocked(d *driver.MetricDatum, origin Origin) {
	now := s.clock.Now()

	i, at, ok := place(s.policy.tiersOf(d.Namespace), d.Timestamp, now)
	if !ok {
		return
	}

	ser := s.seriesFor(d, origin)
	if ser == nil {
		return
	}

	s.roll(ser, now)
	ser.tiers[i].bucketAt(at, d.Unit).fold(d, s.policy.MaxValuesPerBucket)
	ser.received = now
	s.gen++
}

// seriesFor returns the series of d, created when it is new, or nil when the
// store takes no more series of this origin.
func (s *Store) seriesFor(d *driver.MetricDatum, origin Origin) *series {
	k := KeyOf(d.Namespace, d.MetricName, d.Dimensions)

	if ser := s.series[k]; ser != nil {
		return ser
	}

	if origin == OriginInternal && len(s.series) >= s.policy.MaxSeries {
		return nil
	}

	ser := s.policy.emptySeries(d.Namespace, d.Dimensions)
	s.series[k] = ser

	if len(s.series) == s.policy.MaxSeries {
		slog.Warn("metric store is full: new series of the emulator's own metrics are dropped",
			"service", s.policy.Service, "series", len(s.series))
	}

	return ser
}

func (p *Policy) emptySeries(namespace string, dims map[string]string) *series {
	rules := p.tiersOf(namespace)

	return &series{dims: maps.Clone(dims), rules: rules, tiers: make([]tier, len(rules))}
}

// bucketAt returns the bucket that starts at at, created when it is new. The
// common case is the newest bucket or one after it.
func (t *tier) bucketAt(at time.Time, unit string) *bucket {
	bs := *t

	// after is the first bucket that starts after at.
	after := len(bs)
	if after > 0 && at.Before(bs[after-1].at) {
		after = sort.Search(len(bs), func(i int) bool { return bs[i].at.After(at) })
	}

	for i := after - 1; i >= 0 && bs[i].at.Equal(at); i-- {
		if bs[i].unit == unit {
			return &bs[i]
		}
	}

	*t = slices.Insert(bs, after, bucket{at: at, unit: unit})

	return &(*t)[after]
}

// roll moves the buckets that are too old for their tier into a later one and
// drops those past the last. It reports whether it moved any. It only looks at
// buckets that are due, so its cost does not grow with the series.
func (s *Store) roll(ser *series, now time.Time) bool {
	moved := false

	for i, bs := range ser.tiers {
		due := 0

		for ; due < len(bs); due++ {
			b := &bs[due]

			to, at, ok := place(ser.rules, b.at, now)
			if ok && to <= i {
				break
			}

			if ok {
				ser.tiers[to].bucketAt(at, b.unit).merge(b, s.policy.MaxValuesPerBucket)
			}

			*b = bucket{} // free its values
		}

		ser.tiers[i] = bs[due:]
		moved = moved || due > 0
	}

	return moved
}

func (ser *series) empty() bool { return ser.newest() == nil }

// newest returns the bucket with the newest data, or nil without any.
func (ser *series) newest() *bucket {
	for _, bs := range ser.tiers {
		if len(bs) > 0 {
			return &bs[len(bs)-1]
		}
	}

	return nil
}

// Query returns the buckets of k that start in [from, to), oldest first. Data
// kept at a coarser resolution than period is left out, as the clouds do for a
// period shorter than the retained one. The datums carry no metric name or
// dimensions: they are those of k.
func (s *Store) Query(k SeriesKey, from, to time.Time, period time.Duration) []driver.MetricDatum {
	s.mu.Lock()
	defer s.mu.Unlock()

	ser := s.series[k]
	if ser == nil {
		return nil
	}

	if s.roll(ser, s.clock.Now()) {
		s.gen++
	}

	var out []driver.MetricDatum

	for t, bs := range slices.Backward(ser.tiers) {
		if ser.rules[t].Resolution > period {
			continue
		}

		first := sort.Search(len(bs), func(i int) bool { return !bs[i].at.Before(from) })

		for i := first; i < len(bs) && bs[i].at.Before(to); i++ {
			out = append(out, bs[i].datum())
		}
	}

	return out
}

// Align rounds the start of a query of a namespace down to the resolution data
// of that age is kept at, so the query sees the whole of its first bucket.
func (s *Store) Align(namespace string, from time.Time) time.Time {
	_, start, _ := place(s.policy.tiersOf(namespace), from, s.clock.Now())

	return start
}

// Match lists the series that have data, sorted by key. An empty namespace or
// name matches every one, and dims matches a series that has at least these.
func (s *Store) Match(namespace, name string, dims map[string]string) []Series {
	now := s.clock.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	var out []Series

	for k, ser := range s.series {
		if (namespace == "" || k.Namespace == namespace) && (name == "" || k.Name == name) && hasDims(ser.dims, dims) && s.settle(k, now) {
			b := ser.newest()

			out = append(out, Series{
				Key: k, Dimensions: maps.Clone(ser.dims), Received: ser.received, Newest: b.time(), Unit: b.unit,
			})
		}
	}

	slices.SortFunc(out, func(a, b Series) int { return a.Key.compare(b.Key) })

	return out
}

// settle rolls a series and removes it once all its data is gone. It reports
// whether the series still has data.
func (s *Store) settle(k SeriesKey, now time.Time) bool {
	ser := s.series[k]

	if s.roll(ser, now) {
		s.gen++
	}

	if ser.empty() {
		delete(s.series, k)

		// A Query may have rolled its last data away before.
		s.gen++

		return false
	}

	return true
}

// Delete removes a series.
func (s *Store) Delete(k SeriesKey) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.series[k]; ok {
		delete(s.series, k)

		s.gen++
	}
}

// Compact applies the retention to every series, also those nothing writes or
// reads, and reports whether that changed anything.
func (s *Store) Compact(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	before := s.gen

	for k := range s.series {
		s.settle(k, now)
	}

	return s.gen != before
}

// Generation grows with every change of the stored data.
func (s *Store) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.gen
}

// Watch records that an alarm reads the metrics, so a put can evaluate the
// alarms on its own metrics and no others.
func (s *Store) Watch(alarm string, metrics []Metric) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, m := range metrics {
		if s.watchers[m] == nil {
			s.watchers[m] = map[string]struct{}{}
		}

		s.watchers[m][alarm] = struct{}{}
	}
}

// Unwatch reverts Watch for an alarm that is deleted or changes its metrics.
func (s *Store) Unwatch(alarm string, metrics []Metric) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, m := range metrics {
		delete(s.watchers[m], alarm)

		if len(s.watchers[m]) == 0 {
			delete(s.watchers, m)
		}
	}
}

// Watchers returns the alarms that read any of the metrics, sorted.
func (s *Store) Watchers(metrics map[Metric]bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	alarms := map[string]struct{}{}

	for m := range metrics {
		maps.Copy(alarms, s.watchers[m])
	}

	return slices.Sorted(maps.Keys(alarms))
}

func (k SeriesKey) compare(o SeriesKey) int {
	return cmp.Or(strings.Compare(k.Namespace, o.Namespace), strings.Compare(k.Name, o.Name), strings.Compare(k.Dims, o.Dims))
}

func hasDims(have, want map[string]string) bool {
	for k, v := range want {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}

	return true
}

// canonicalDims renders dimensions in key order. The separators are control
// characters, which no cloud allows in a dimension.
func canonicalDims(dims map[string]string) string {
	if len(dims) == 0 {
		return ""
	}

	var b strings.Builder

	for _, k := range slices.Sorted(maps.Keys(dims)) {
		b.WriteString(k)
		b.WriteByte('\x1f')
		b.WriteString(dims[k])
		b.WriteByte('\x1e')
	}

	return b.String()
}
