package metricstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var errCounts = errors.New("a point needs one count per value")

// seriesSnapshot is one saved series, with its buckets oldest first.
type seriesSnapshot struct {
	Namespace  string            `json:"namespace"`
	Name       string            `json:"name"`
	Dimensions map[string]string `json:"dimensions,omitempty"`
	Received   time.Time         `json:"received"`
	Points     []pointSnapshot   `json:"points"`
}

// pointSnapshot is one saved bucket. A bucket of one sample has only a value.
type pointSnapshot struct {
	At     time.Time      `json:"t"`
	Unit   string         `json:"u,omitempty"`
	Value  *float64       `json:"v,omitempty"`
	Stats  *statsSnapshot `json:"s,omitempty"`
	Values []float64      `json:"values,omitempty"`
	Counts []float64      `json:"counts,omitempty"`
	Typed  *typedSnapshot `json:"typed,omitempty"`
}

// typedSnapshot is what a Cloud Monitoring point has besides its number.
type typedSnapshot struct {
	Start        time.Time      `json:"start"`
	Bool         *bool          `json:"bool,omitempty"`
	Int64        *int64         `json:"int64,omitempty"`
	String       *string        `json:"string,omitempty"`
	Distribution map[string]any `json:"distribution,omitempty"`
}

type statsSnapshot struct {
	Count float64 `json:"n"`
	Sum   float64 `json:"sum"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
}

// Snapshot returns the series as JSON, in key order.
func (s *Store) Snapshot() (json.RawMessage, error) {
	return json.Marshal(s.saved())
}

// saved copies the series under the lock, so encoding them does not hold it.
func (s *Store) saved() []seriesSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]seriesSnapshot, 0, len(s.series))

	for _, k := range slices.SortedFunc(maps.Keys(s.series), SeriesKey.compare) {
		ser := s.series[k]
		// The dimensions of a series never change, so the copy shares them.
		saved := seriesSnapshot{Namespace: k.Namespace, Name: k.Name, Dimensions: ser.dims, Received: ser.received}

		for _, bs := range slices.Backward(ser.tiers) {
			for j := range bs {
				saved.Points = append(saved.Points, pointOf(&bs[j]))
			}
		}

		out = append(out, saved)
	}

	return out
}

func pointOf(b *bucket) pointSnapshot {
	d := b.datum()
	p := pointSnapshot{At: d.Timestamp, Unit: d.Unit, Values: d.Values, Counts: d.Counts}

	if st := d.StatisticValues; st != nil {
		p.Stats = &statsSnapshot{Count: st.SampleCount, Sum: st.Sum, Min: st.Minimum, Max: st.Maximum}
	} else {
		p.Value = &d.Value
	}

	if g := d.GCP; g != nil {
		p.Typed = &typedSnapshot{
			Start: g.StartTime, Bool: g.BoolValue, Int64: g.Int64Value, String: g.StringValue, Distribution: g.Distribution,
		}
	}

	return p
}

func (p *pointSnapshot) datum() driver.MetricDatum {
	d := driver.MetricDatum{Timestamp: p.At, Unit: p.Unit, Values: p.Values, Counts: p.Counts}

	if p.Value != nil {
		d.Value = *p.Value
	}

	if st := p.Stats; st != nil {
		d.StatisticValues = &driver.StatisticSet{SampleCount: st.Count, Sum: st.Sum, Minimum: st.Min, Maximum: st.Max}
	}

	if g := p.Typed; g != nil {
		d.GCP = &driver.GCPPointMeta{
			StartTime: g.Start, BoolValue: g.Bool, Int64Value: g.Int64, StringValue: g.String, Distribution: g.Distribution,
		}
	}

	return d
}

// Restore replaces the series with saved ones. Data that is past the retention
// by now is left out.
func (s *Store) Restore(raw json.RawMessage) error {
	var saved []seriesSnapshot
	if err := json.Unmarshal(raw, &saved); err != nil {
		return fmt.Errorf("metric series: %w", err)
	}

	for i := range saved {
		for j := range saved[i].Points {
			if p := &saved[i].Points[j]; len(p.Values) != len(p.Counts) {
				return fmt.Errorf("metric series %s %s: %w", saved[i].Namespace, saved[i].Name, errCounts)
			}
		}
	}

	now := s.clock.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.series = make(map[SeriesKey]*series, len(saved))

	for i := range saved {
		s.restoreSeries(&saved[i], now)
	}

	s.gen++

	return nil
}

func (s *Store) restoreSeries(saved *seriesSnapshot, now time.Time) {
	k := KeyOf(saved.Namespace, saved.Name, saved.Dimensions)

	ser := s.policy.emptySeries(saved.Namespace, saved.Dimensions)
	ser.received = saved.Received
	s.series[k] = ser

	for j := range saved.Points {
		d := saved.Points[j].datum()

		i, at, ok := place(ser.rules, d.Timestamp, now)
		if !ok {
			continue
		}

		b := bucketOf(&d)
		ser.tiers[i].bucketAt(at, d.Unit).merge(&b, s.policy.MaxValuesPerBucket)
	}

	s.settle(k, now)
}
