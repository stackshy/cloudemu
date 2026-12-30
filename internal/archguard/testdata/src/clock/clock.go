package clock

import (
	"time"

	cfg "github.com/stackshy/cloudemu/v2/config"
)

type handler struct{ clock cfg.Clock }

func (h *handler) good() time.Time { return h.clock.Now() }

func (h *handler) bad() time.Duration {
	start := time.Now()   // want
	_ = time.Until(start) // want

	return time.Since(start) // want
}

var nowFunc = time.Now // want

func defaultClock() cfg.Clock { return cfg.RealClock{} } // want

func pointerClock() cfg.Clock { return &cfg.RealClock{} } // want
