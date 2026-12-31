package server

import (
	"cmp"
	"slices"
)

// OpenGates are gates that let every request through.
func OpenGates() Gates { return testGates() }

// HandlersOf returns the handlers of s in the order they were given, so the
// router tests can build a router from a cloud's server.
func HandlersOf(s *Server) []Handler {
	var es []*entry

	for _, tier := range s.pipeline.router.tiers {
		for _, e := range tier {
			if e.members == nil {
				es = append(es, e)
			}

			es = append(es, e.members...)
		}
	}

	slices.SortFunc(es, func(a, b *entry) int { return cmp.Compare(a.order, b.order) })

	var hs []Handler

	for _, e := range es {
		if len(hs) == 0 || hs[len(hs)-1] != e.handler {
			hs = append(hs, e.handler)
		}
	}

	return hs
}
