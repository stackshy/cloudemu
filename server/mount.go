package server

import (
	"net/http"
	"strings"
)

// Mounted returns the handler that puts s, a server with its own gates, under a
// path prefix of another one. c writes the errors of the route.
func Mounted(service, prefix string, c Codec, s *Server) Handler {
	return &mounted{Server: s, route: Route{Service: service, Match: Match{PathPrefix: prefix}, Codec: c, Mount: s}}
}

type mounted struct {
	*Server
	route Route
}

// Routes implements Handler.
func (m *mounted) Routes() []Route { return []Route{m.route} }

// mountOf returns the server mounted at the path of r, or nil. It takes the
// request as it came in: a path that only a normalizer turns into one under a
// mount does not reach the mounted server.
func (rt *Router) mountOf(r *http.Request) *Server {
	for _, e := range rt.tiers[tierMount] {
		if strings.HasPrefix(r.URL.Path, e.route.Match.PathPrefix) {
			return e.route.Mount
		}
	}

	return nil
}

// serveMounted answers r with the server mounted at its path, if there is one.
// That server authenticates a sub-request too: the caller proved nothing to it.
func (p *Pipeline) serveMounted(w http.ResponseWriter, r *http.Request) bool {
	m := p.router.mountOf(r)
	if m == nil {
		return false
	}

	r, _ = enter(r)
	m.ServeHTTP(w, r)

	return true
}

// mountsPrefix reports whether r sets only what a mount uses. The rest would be
// ignored, since the mounted server runs its own stages.
func (r *Route) mountsPrefix() bool {
	prefix := (&Match{PathPrefix: r.Match.PathPrefix}).key()

	return r.Match.PathPrefix != "" && r.Match.key() == prefix && len(r.Match.Methods) == 0 &&
		r.Owns == nil && !r.Catchall && r.Group == "" && r.Public == nil && r.Auth == "" && r.Locks == LockEnforced
}
