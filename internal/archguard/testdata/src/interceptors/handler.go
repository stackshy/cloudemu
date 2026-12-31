// archguard:path server/aws/sqs/handler.go
package sqs

import (
	"net/http"
	"time"
)

type config struct{ Latency, Timeout time.Duration }

type Handler struct {
	cfg config
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	time.Sleep(h.cfg.Latency) // want
}

func (h *Handler) delayed() <-chan time.Time {
	d := h.cfg.Latency

	return time.After(d) // want
}

func (h *Handler) poll() <-chan time.Time { return time.After(h.cfg.Timeout) }
