package chaos_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
)

// TestChaosActiveInfo: Active describes what runs now, oldest first, without
// what expired or was removed.
func TestChaosActiveInfo(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := config.NewFakeClock(start)
	e := chaos.New(clock)
	gcs := chaos.Filter{Cloud: "gcp", Native: "gcs"}

	first := e.Apply(chaos.Only(gcs, chaos.LatencySpike("storage", 200*time.Millisecond, time.Second))).Info()
	e.Apply(chaos.ServiceOutage("compute", time.Minute))
	failure := e.Apply(chaos.ProbabilisticFailure("database", "PutItem", cerrors.New(cerrors.Unavailable, "x"), 0.5, time.Minute))
	e.Apply(chaos.Throttle("messagequeue", "", 5, time.Minute))
	e.Apply(chaos.Composite(chaos.ServiceOutage("dns", time.Minute)))

	assert.Equal(t, chaos.Info{
		ID: 1, Kind: chaos.KindLatency, Filter: chaos.Filter{Cloud: "gcp", Service: "storage", Native: "gcs"},
		Latency: 200 * time.Millisecond, Expires: start.Add(time.Second),
	}, first)

	outage := chaos.Info{ID: 2, Kind: chaos.KindOutage, Filter: chaos.Filter{Service: "compute"}, Expires: start.Add(time.Minute)}
	throttle := chaos.Info{ID: 4, Kind: chaos.KindThrottle, Filter: chaos.Filter{Service: "messagequeue"}, RPS: 5, Expires: start.Add(time.Minute)}
	composite := chaos.Info{ID: 5, Kind: "*chaos.composite"}

	assert.Equal(t, []chaos.Info{first, outage, {
		ID: 3, Kind: chaos.KindFailure, Filter: chaos.Filter{Service: "database", Operation: "PutItem"}, Rate: 0.5, Expires: start.Add(time.Minute),
	}, throttle, composite}, e.Active())

	clock.Advance(time.Second)

	assert.True(t, e.Remove(failure.Info().ID))
	assert.False(t, e.Remove(failure.Info().ID), "removed twice")
	assert.Equal(t, []chaos.Info{outage, throttle, composite}, e.Active())
}

// TestChaosRecordedBounded: a scenario that runs for a long time keeps only
// the latest events.
func TestChaosRecordedBounded(t *testing.T) {
	const calls, limit = 250_001, 100_000

	e := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	e.Apply(chaos.ServiceOutage("storage", time.Hour))

	c := &config.Call{Op: config.Op{Service: "storage", Operation: "GetObject", CanFail: true}}
	for range calls - 1 {
		e.Check(c)
	}

	c.Operation = "Last"
	e.Check(c)

	got := e.Recorded()
	assert.LessOrEqual(t, len(got), limit)
	assert.GreaterOrEqual(t, len(got), limit/2)
	assert.Equal(t, "Last", got[len(got)-1].Operation)
}
