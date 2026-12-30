package server

import (
	"net/http"
	"strings"
)

// Mounted returns the handler that puts s, a server with its own gates, under
// paths of another one: each is a path prefix or a template. c writes the errors
// of the routes.
func Mounted(service string, c Codec, s *Server, paths ...Match) Handler {
	m := &mounted{Server: s}
	for i := range paths {
		m.routes = append(m.routes, Route{Service: service, Match: paths[i], Codec: c, Mount: s})
	}

	return m
}

type mounted struct {
	*Server
	routes []Route
}

// Routes implements Handler.
func (m *mounted) Routes() []Route { return m.routes }

// mountOf returns the server mounted at the path of r, or nil. It takes the
// request as it came in: a path that only a normalizer turns into one under a
// mount does not reach the mounted server.
func (rt *Router) mountOf(r *http.Request) *Server {
	for _, e := range rt.tiers[tierMount] {
		if e.hasTmpl {
			if e.tmpl.match(splitPath(r.URL.Path)) {
				return e.route.Mount
			}

			continue
		}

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

// mountsPath reports whether r sets only what a mount uses, a path prefix or a
// template of a fixed shape. The rest would be ignored, since the mounted server
// runs its own stages.
func (r *Route) mountsPath() bool {
	path := Match{PathPrefix: r.Match.PathPrefix, Template: r.Match.Template}

	return path.PathPrefix+path.Template != "" && !strings.Contains(path.Template, "**") &&
		r.Match.key() == path.key() && len(r.Match.Methods) == 0 &&
		r.Owns == nil && !r.Catchall && r.Group == "" && r.Public == nil && r.Auth == "" && r.Locks == LockEnforced
}
