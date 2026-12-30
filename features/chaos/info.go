package chaos

import (
	"fmt"
	"time"
)

// The kinds of the scenarios this package builds, as Info.Kind reports them.
const (
	KindOutage   = "outage"
	KindLatency  = "latency"
	KindFailure  = "failure"
	KindThrottle = "throttle"
)

// Info describes an applied scenario. Only the parameters its kind uses are
// set. Expires is zero for a scenario without one window: a Composite or one
// the caller wrote.
type Info struct {
	ID      uint64
	Kind    string // one of the Kind constants, or the Go type
	Filter  Filter
	Latency time.Duration // KindLatency
	Rate    float64       // KindFailure
	RPS     int           // KindThrottle
	Expires time.Time
}

// describer is implemented by the scenarios that can say what they do.
type describer interface{ describe() Info }

func infoOf(id uint64, s Scenario) Info {
	info := Info{Kind: fmt.Sprintf("%T", s)}
	if d, ok := s.(describer); ok {
		info = d.describe()
	}

	info.ID = id

	return info
}

func (o *outage) describe() Info {
	return Info{Kind: KindOutage, Filter: o.filter, Expires: o.end}
}

func (l *latencySpike) describe() Info {
	return Info{Kind: KindLatency, Filter: l.filter, Latency: l.extra, Expires: l.end}
}

func (f *probabilisticFailure) describe() Info {
	return Info{Kind: KindFailure, Filter: f.filter, Rate: f.p, Expires: f.end}
}

func (t *throttle) describe() Info {
	return Info{Kind: KindThrottle, Filter: t.filter, RPS: t.qps, Expires: t.end}
}

// describe adds the fields the inner scenario leaves open.
func (o *only) describe() Info {
	info := infoOf(0, o.Scenario)

	for _, f := range []struct {
		inner *string
		outer string
	}{
		{&info.Filter.Cloud, o.filter.Cloud},
		{&info.Filter.Service, o.filter.Service},
		{&info.Filter.Native, o.filter.Native},
		{&info.Filter.Operation, o.filter.Operation},
	} {
		if *f.inner == "" {
			*f.inner = f.outer
		}
	}

	return info
}
