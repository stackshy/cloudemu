package chaos

import (
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
)

// window holds the common "active from start to start+duration" timing logic.
// All scenarios with a duration embed it. The start (and thus end) is bound to
// the engine's clock when the scenario is applied (see bind), so the window is
// relative to the engine clock, not wall-clock at construction. This keeps
// FakeClock-driven deterministic tests working. Until bound, the window is
// inactive.
type window struct {
	duration time.Duration
	start    time.Time
	end      time.Time
	bound    bool
}

func newWindow(duration time.Duration) window {
	return window{duration: duration}
}

// bind stamps the window's start/end from the engine clock at Apply time.
// It is idempotent: an already-bound window keeps its original start, so a
// scenario is only ever anchored once.
func (w *window) bind(clock config.Clock) {
	if w.bound {
		return
	}

	w.start = clock.Now()
	w.end = w.start.Add(w.duration)
	w.bound = true
}

func (w window) active(now time.Time) bool {
	if !w.bound {
		return false
	}

	return !now.Before(w.start) && now.Before(w.end)
}

// Filter selects driver calls by their labels. Service is the capability label
// ("storage") and Native the provider's own name for it ("s3", "gcs"). An empty
// field matches any call.
type Filter struct {
	Cloud, Service, Native, Operation string
}

func (f Filter) matches(c *config.Call) bool {
	return (f.Cloud == "" || f.Cloud == c.Cloud) &&
		(f.Service == "" || f.Service == c.Service) &&
		(f.Native == "" || f.Native == c.Native) &&
		(f.Operation == "" || f.Operation == c.Operation)
}

// only applies the inner scenario to the calls the filter matches.
type only struct {
	Scenario
	filter Filter
}

// Only narrows s to the calls f matches, for example an outage of storage in
// one cloud when one engine serves several.
func Only(f Filter, s Scenario) Scenario {
	return &only{Scenario: s, filter: f}
}

func (o *only) EffectOn(now time.Time, c *config.Call) Effect {
	if !o.filter.matches(c) {
		return Effect{}
	}

	return o.Scenario.EffectOn(now, c)
}

func (o *only) bind(clock config.Clock) {
	if b, ok := o.Scenario.(clockBinder); ok {
		b.bind(clock)
	}
}

// outage makes every operation on a service fail with ServiceUnavailable.
type outage struct {
	window
	filter Filter
}

// ServiceOutage simulates service svc being completely down for duration.
// Every call to it returns a ServiceUnavailable error during the window;
// after the window, calls succeed normally again. An empty svc takes every
// service down.
func ServiceOutage(svc string, duration time.Duration) Scenario {
	return &outage{
		window: newWindow(duration),
		filter: Filter{Service: svc},
	}
}

func (o *outage) EffectOn(_ time.Time, c *config.Call) Effect {
	if !o.filter.matches(c) {
		return Effect{}
	}

	return Effect{Error: injected(cerrors.Unavailable, c.Service+": service unavailable (chaos)")}
}

func (o *outage) Active(now time.Time) bool { return o.window.active(now) }

// latencySpike adds extra latency to every op on a service.
type latencySpike struct {
	window
	filter Filter
	extra  time.Duration
}

// LatencySpike makes every call to service svc take an extra extra duration
// for the next duration window. Useful for testing client-side timeouts.
func LatencySpike(svc string, extra, duration time.Duration) Scenario {
	return &latencySpike{
		window: newWindow(duration),
		filter: Filter{Service: svc},
		extra:  extra,
	}
}

func (l *latencySpike) EffectOn(_ time.Time, c *config.Call) Effect {
	if !l.filter.matches(c) {
		return Effect{}
	}

	return Effect{Latency: l.extra}
}

func (l *latencySpike) Active(now time.Time) bool { return l.window.active(now) }

// probabilisticFailure injects err with probability p for the configured op.
type probabilisticFailure struct {
	window
	filter Filter
	err    error
	p      float64
}

// ProbabilisticFailure injects err on a fraction p (0.0-1.0) of calls to
// service.operation, for the next duration window. If op is empty, applies
// to every operation on the service.
func ProbabilisticFailure(svc, op string, err error, p float64, duration time.Duration) Scenario {
	return &probabilisticFailure{
		window: newWindow(duration),
		filter: Filter{Service: svc, Operation: op},
		err:    err,
		p:      p,
	}
}

func (f *probabilisticFailure) EffectOn(_ time.Time, c *config.Call) Effect {
	if !f.filter.matches(c) || randFloat() >= f.p {
		return Effect{}
	}

	return Effect{Error: f.err}
}

func (f *probabilisticFailure) Active(now time.Time) bool { return f.window.active(now) }

// throttle returns Throttled once its token bucket is empty.
type throttle struct {
	window
	filter  Filter
	qps     int
	limiter *ratelimit.Limiter // set by bind
}

// Throttle simulates rate-limit pressure on service.operation: a token bucket
// of qps calls that refills at qps per second. Calls beyond it return
// Throttled. If op is empty, every operation on the service shares the bucket.
// Active for duration.
func Throttle(svc, op string, qps int, duration time.Duration) Scenario {
	if qps < 1 {
		qps = 1
	}

	return &throttle{
		window: newWindow(duration),
		filter: Filter{Service: svc, Operation: op},
		qps:    qps,
	}
}

func (t *throttle) bind(clock config.Clock) {
	if t.bound {
		return
	}

	t.window.bind(clock)
	t.limiter = ratelimit.New(float64(t.qps), t.qps, clock)
}

func (t *throttle) EffectOn(_ time.Time, c *config.Call) Effect {
	if !t.filter.matches(c) || t.limiter == nil || t.limiter.Allow() == nil {
		return Effect{}
	}

	return Effect{Error: injected(cerrors.Throttled, c.Service+": throttled (chaos)")}
}

func (t *throttle) Active(now time.Time) bool { return t.window.active(now) }

// composite combines multiple scenarios. Latencies sum; the first non-nil
// error wins; the composite is active while any inner scenario is active.
type composite struct {
	scenarios []Scenario
}

// Composite combines several scenarios into one. The merged Effect adds
// latencies and uses the first non-nil error.
func Composite(scenarios ...Scenario) Scenario {
	return &composite{scenarios: scenarios}
}

func (c *composite) EffectOn(now time.Time, call *config.Call) Effect {
	var out Effect

	for _, s := range c.scenarios {
		if !s.Active(now) {
			continue
		}

		eff := s.EffectOn(now, call)
		out.Latency += eff.Latency

		if out.Error == nil && eff.Error != nil {
			out.Error = eff.Error
		}
	}

	return out
}

func (c *composite) Active(now time.Time) bool {
	for _, s := range c.scenarios {
		if s.Active(now) {
			return true
		}
	}

	return false
}

// bind propagates the engine clock to every child that has a time-bounded
// window, so a composite anchors all its children at Apply time.
func (c *composite) bind(clock config.Clock) {
	for _, s := range c.scenarios {
		if b, ok := s.(clockBinder); ok {
			b.bind(clock)
		}
	}
}
