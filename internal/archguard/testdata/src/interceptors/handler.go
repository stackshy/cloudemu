// archguard:path server/aws/sqs/handler.go
package sqs

import (
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/features/inject"      // want
	"github.com/stackshy/cloudemu/v2/features/metrics/sub" // want
	"github.com/stackshy/cloudemu/v2/features/topology"
)

type config struct{ Latency, Timeout time.Duration }

type Handler struct {
	faults *inject.Injector
	topo   *topology.Engine
	cfg    config
	m      sub.Thing
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h.faults.Check("sqs", "SendMessage"); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)

		return
	}

	time.Sleep(h.cfg.Latency) // want
}

func (h *Handler) delayed() <-chan time.Time {
	d := h.cfg.Latency

	return time.After(d) // want
}

func (h *Handler) poll() <-chan time.Time { return time.After(h.cfg.Timeout) }
