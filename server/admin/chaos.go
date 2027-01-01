package admin

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
)

// chaosEndpoint lists, starts and stops chaos scenarios; a path below it is
// the id of one.
const chaosEndpoint = "chaos"

// chaosIDPrefix starts every scenario id on the wire.
const chaosIDPrefix = "c-"

// ChaosScenario is a scenario on the wire. Durations are Go duration strings.
type ChaosScenario struct {
	ID       string `json:"id,omitempty"` // answers only
	Scenario string `json:"scenario"`
	FaultFilter
	Operation string  `json:"operation,omitempty"`
	Duration  string  `json:"duration,omitempty"` // requests only
	Latency   string  `json:"latency,omitempty"`  // latency
	Rate      float64 `json:"rate,omitempty"`     // failure
	RPS       int     `json:"rps,omitempty"`      // throttle
	Expires   string  `json:"expires,omitempty"`  // answers only
}

// serveChaos answers the chaos endpoint. id is the path below it, "" for the
// endpoint itself.
func (c *Control) serveChaos(w http.ResponseWriter, r *http.Request, id string) {
	switch {
	case id != "" && r.Method == http.MethodDelete:
		c.stopScenario(w, id)
	case id != "":
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{errorKey: "a chaos scenario only takes DELETE"})
	case r.Method == http.MethodPost:
		s, err := decodeScenario(r.Body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{errorKey: err.Error()})

			return
		}

		info := c.chaos.Apply(s).Info()
		writeJSON(w, http.StatusOK, chaosScenarioOf(&info))
	case r.Method == http.MethodGet:
		out := []ChaosScenario{}

		active := c.chaos.Active()
		for i := range active {
			out = append(out, chaosScenarioOf(&active[i]))
		}

		writeJSON(w, http.StatusOK, map[string]any{"scenarios": out})
	case r.Method == http.MethodDelete:
		c.chaos.Stop()
		writeJSON(w, http.StatusOK, map[string]string{statusKey: statusStopped})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{errorKey: "chaos requires GET, POST or DELETE"})
	}
}

func (c *Control) stopScenario(w http.ResponseWriter, id string) {
	n, err := strconv.ParseUint(strings.TrimPrefix(id, chaosIDPrefix), 10, 64)
	if err != nil || chaosID(n) != id || !c.chaos.Remove(n) {
		writeJSON(w, http.StatusNotFound, map[string]string{errorKey: fmt.Sprintf("no chaos scenario %q", id)})

		return
	}

	writeJSON(w, http.StatusOK, map[string]string{statusKey: statusStopped})
}

func chaosID(n uint64) string { return chaosIDPrefix + strconv.FormatUint(n, 10) }

// decodeScenario reads and checks a scenario.
func decodeScenario(body io.Reader) (chaos.Scenario, error) {
	var in ChaosScenario
	if err := decodeFault(body, &in); err != nil {
		return nil, err
	}

	if in.ID != "" || in.Expires != "" {
		return nil, fmt.Errorf("%w: id and expires are set by the server", errFault)
	}

	if err := in.check(); err != nil {
		return nil, err
	}

	d, err := positiveDuration("duration", in.Duration)
	if err != nil {
		return nil, err
	}

	s, err := in.build(d)
	if err != nil {
		return nil, err
	}

	return chaos.Only(chaos.Filter{Cloud: in.Cloud, Service: in.Service, Native: in.Native, Operation: in.Operation}, s), nil
}

// build returns the scenario for every call; the caller narrows it.
func (in *ChaosScenario) build(d time.Duration) (chaos.Scenario, error) {
	switch in.Scenario {
	case chaos.KindOutage:
		return chaos.ServiceOutage("", d), nil
	case chaos.KindLatency:
		extra, err := positiveDuration("latency", in.Latency)
		if err != nil {
			return nil, err
		}

		return chaos.LatencySpike("", extra, d), nil
	case chaos.KindFailure:
		if in.Rate <= 0 || in.Rate > 1 {
			return nil, fmt.Errorf("%w: failure needs a rate above 0 and at most 1", errFault)
		}

		return chaos.ProbabilisticFailure("", "", cerrors.New(cerrors.Unavailable, "service unavailable (chaos)"), in.Rate, d), nil
	case chaos.KindThrottle:
		if in.RPS < 1 {
			return nil, fmt.Errorf("%w: throttle needs rps of 1 or more", errFault)
		}

		return chaos.Throttle("", "", in.RPS, d), nil
	}

	return nil, fmt.Errorf("%w: unknown scenario %q, want one of %s", errFault, in.Scenario,
		strings.Join([]string{chaos.KindOutage, chaos.KindLatency, chaos.KindFailure, chaos.KindThrottle}, ", "))
}

func positiveDuration(field, v string) (time.Duration, error) {
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf(`%w: %s %q: want a duration above 0, such as "30s"`, errFault, field, v)
	}

	return d, nil
}

func chaosScenarioOf(info *chaos.Info) ChaosScenario {
	out := ChaosScenario{
		ID: chaosID(info.ID), Scenario: info.Kind,
		FaultFilter: FaultFilter{Cloud: info.Filter.Cloud, Service: info.Filter.Service, Native: info.Filter.Native},
		Operation:   info.Filter.Operation, Rate: info.Rate, RPS: info.RPS,
	}

	if info.Latency > 0 {
		out.Latency = info.Latency.String()
	}

	if !info.Expires.IsZero() {
		out.Expires = info.Expires.UTC().Format(time.RFC3339Nano)
	}

	return out
}
