package metricstore

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

// Writes, reads, compaction, snapshots and restores of one store run at once,
// and no write to a series is lost.
func TestConcurrentUse(t *testing.T) {
	s, fc := newTestStore(CloudWatchPolicy())

	const workers, puts = 4, 300

	var writers, others sync.WaitGroup

	stop := make(chan struct{})

	for w := range workers {
		writers.Go(func() {
			for i := range puts {
				d := value(fc.Now(), float64(i))
				d.Dimensions = map[string]string{"shared": strconv.Itoa(i % 3)}
				s.Put(d, Origin(w%2))
			}
		})
	}

	for _, read := range []func(){
		func() {
			s.Query(KeyOf(testNS, testMetric, map[string]string{"shared": "1"}), time.Time{}, fc.Now(), time.Hour)
		},
		func() {
			for _, ser := range s.Match(testNS, "", nil) {
				ser.Dimensions["shared"] = "mine"
			}
		},
		func() { s.Compact(fc.Now()) },
		func() { s.Generation() },
		func() { fc.Advance(time.Second) },
		func() {
			raw, err := encode(s)
			if err != nil {
				t.Error(err)
			}

			if err := decodeInto(New(config.NewFakeClock(fc.Now()), CloudWatchPolicy()), raw); err != nil {
				t.Error(err)
			}
		},
	} {
		others.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					read()
				}
			}
		})
	}

	writers.Wait()
	close(stop)
	others.Wait()

	total := 0.0

	for _, ser := range s.Freeze() {
		for _, p := range ser.Points {
			if p.Stats != nil {
				total += p.Stats.Count
			} else {
				total++
			}
		}
	}

	if total != workers*puts {
		t.Fatalf("the store counts %v samples, want %d", total, workers*puts)
	}
}
