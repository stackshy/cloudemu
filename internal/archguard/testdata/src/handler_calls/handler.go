package handlercalls

import (
	"slices"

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

func assembled() ([]server.Handler, error) { return nil, nil }

type closer interface{ Close() error }

// The list is a call result.
func fromCall() int {
	hs, _ := assembled()
	n := 0

	for i := range hs {
		if _, ok := hs[i].(closer); ok { // want
			n++
		}
	}

	for _, h := range hs {
		if _, ok := any(h).(closer); ok { // want
			n++
		}
	}

	return n
}

func variadic(hs ...server.Handler) bool {
	_, ok := hs[0].(closer) // want

	return ok
}

type listed struct{ hs []server.Handler }

// The list is a field, a copy or a part of another list.
func (l listed) reach() bool {
	rest := append([]server.Handler{}, l.hs[1:]...)
	_, first := l.hs[0].(closer)  // want
	_, second := rest[0].(closer) // want

	return first && second
}

// A single handler is no list: a gate asks the handler that serves its own
// request.
func one(h server.Handler) bool {
	_, ok := h.(closer)

	return ok
}

func inspect(v any) bool {
	_, ok := v.(closer)

	return ok
}

func first() server.Handler {
	hs, _ := assembled()

	return hs[0] // want
}

func searched() int {
	hs, _ := assembled()

	return slices.IndexFunc(hs, func(h server.Handler) bool {
		_, ok := h.(closer) // want

		return ok
	})
}

// Every call that hands an element on, or the list to code that forgets its
// type, is a site.
func passes() bool {
	hs, _ := assembled()
	collect(hs)                     // want
	collect[server.Handler](hs[1:]) // want
	inspect(hs)                     // want
	inspect(hs[0])                  // want
	one(hs[0])                      // want

	v := any(hs[0])
	w := v
	_, ok := w.(closer) // want

	return ok
}

// Handing the list on as a handler list, or to package server, is fine.
func assembles() *server.Server {
	hs, _ := assembled()
	variadic(hs...)
	count(hs)

	hs = append(hs, hs[0])

	return server.MustNew(server.Gates{}, hs...)
}

// So is calling the methods every handler has.
func matches(hs []server.Handler) bool { return hs[0].Matches(nil) }

// A lookup by name routes a request; a walk over the map is a reach.
func byName(hs map[string]server.Handler) server.Handler {
	for _, h := range hs {
		if _, ok := h.(closer); ok { // want
			return nil
		}
	}

	return hs["name"]
}
