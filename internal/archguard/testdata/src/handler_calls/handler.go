package handlercalls

import (
	"github.com/stackshy/cloudemu/v2/server"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type Handler struct { // want
	compute computedriver.Compute
	network *netdriver.Networking
}

// One driver package, two interfaces: one service.
type single struct {
	a computedriver.Compute
	b computedriver.Compute
}

// A generic collector the handler list is passed to.
func collect[H any](handlers []H) []computedriver.Compute {
	var out []computedriver.Compute

	for _, h := range handlers {
		if c, ok := any(h).(computedriver.Compute); ok { // want
			out = append(out, c)
		}
	}

	return out
}

func closers(hs []server.Handler) int {
	n := 0

	for _, h := range hs {
		switch h.(type) { // want
		case interface{ Close() error }:
			n++
		}
	}

	return n
}

func firstCloses(hs []server.Handler) bool {
	_, ok := hs[0].(interface{ Close() error }) // want

	return ok
}

func local() bool {
	hs := []server.Handler{nil}
	_, ok := hs[0].(interface{ Close() error }) // want

	return ok
}

// Ranging a handler list without asserting is fine.
func count(hs []server.Handler) int {
	n := 0

	for range hs {
		n++
	}

	return n
}

// Asserting over a slice that is not a handler list is fine.
func strs(vs []any) int {
	n := 0

	for _, v := range vs {
		if _, ok := v.(string); ok {
			n++
		}
	}

	return n
}
