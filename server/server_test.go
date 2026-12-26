package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type pathHandler string

func (p pathHandler) Routes() []Route { return pathRoutes(string(p)) }

func (pathHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

// noRoutes is a handler that declares nothing.
type noRoutes struct{ pathHandler }

func (noRoutes) Routes() []Route { return nil }

// pathRoutes is one predicate route for the path p, so two handlers may claim
// the same path and their order decides.
func pathRoutes(p string) []Route {
	return []Route{{Service: "test", Owns: func(r *http.Request) bool { return r.URL.Path == p }}}
}

// namedHandler serves a path; two with the same path differ by name.
type namedHandler struct{ path, name string }

func (h namedHandler) Routes() []Route { return pathRoutes(h.path) }

func (namedHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

// schemeHandler declares a route whose scheme no gate knows.
type schemeHandler struct{ pathHandler }

func (schemeHandler) Routes() []Route {
	return []Route{{Service: "test", Auth: "other", Owns: func(*http.Request) bool { return true }}}
}

func TestNewRejectsBadGates(t *testing.T) {
	with := func(change func(*Gates)) Gates {
		g := testGates()
		change(&g)

		return g
	}

	tests := []struct {
		name    string
		gates   Gates
		hs      []Handler
		wantErr error
	}{
		{name: "no cloud", gates: with(func(g *Gates) { g.Cloud = "" }), hs: []Handler{pathHandler("/a")}, wantErr: errNoCloud},
		{name: "no clock", gates: with(func(g *Gates) { g.Clock = nil }), wantErr: errNilGate},
		{name: "no codec", gates: with(func(g *Gates) { g.Codec = nil }), wantErr: errNilGate},
		{name: "no admitter", gates: with(func(g *Gates) { g.Admit = nil }), wantErr: errNilGate},
		{name: "no scope", gates: with(func(g *Gates) { g.Scope = nil }), wantErr: errNilGate},
		{name: "no authorizer", gates: with(func(g *Gates) { g.Authorize = nil }), wantErr: errNilGate},
		{name: "no containers", gates: with(func(g *Gates) { g.Containers = nil }), wantErr: errNilGate},
		{name: "no locks", gates: with(func(g *Gates) { g.Locks = nil }), wantErr: errNilGate},
		{name: "no audit", gates: with(func(g *Gates) { g.Audit = nil }), wantErr: errNilGate},
		{name: "default scheme unknown", gates: with(func(g *Gates) { g.DefaultAuth = "other" }), wantErr: errNoAuthenticator},
		{name: "route scheme unknown", gates: testGates(), hs: []Handler{schemeHandler{}}, wantErr: errNoAuthenticator},
		{name: "nil handler", gates: testGates(), hs: []Handler{pathHandler("/a"), nil}, wantErr: errNilHandler},
		{name: "no routes", gates: testGates(), hs: []Handler{noRoutes{}}, wantErr: ErrBadRoute},
		{name: "no handlers", gates: testGates()},
		{name: "handlers", gates: testGates(), hs: []Handler{pathHandler("/a"), pathHandler("/b")}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(tc.gates, tc.hs...)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("New error = %v, want %v", err, tc.wantErr)
			}

			if (s == nil) != (tc.wantErr != nil) {
				t.Fatalf("New server = %v with error %v", s, err)
			}
		})
	}
}

func TestMustNewPanicsOnError(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("MustNew without a cloud did not panic")
		}
	}()

	MustNew(Gates{}, pathHandler("/a"))
}

// TestNewKeepsOrderAndItsOwnCopy checks the first handler in the given order
// wins, and that changing the caller's slice afterwards changes nothing.
func TestNewKeepsOrderAndItsOwnCopy(t *testing.T) {
	first := namedHandler{path: "/a", name: "first"}
	hs := []Handler{first, pathHandler("/b"), namedHandler{path: "/a", name: "second"}}
	s := MustNew(testGates(), hs...)

	hs[0] = pathHandler("/x")

	if _, _, got := s.Resolve(httptest.NewRequest(http.MethodGet, "/a", nil)); got != first {
		t.Fatalf("Resolve(/a) = %v, want the first /a handler", got)
	}

	if _, _, got := s.Resolve(httptest.NewRequest(http.MethodGet, "/x", nil)); got != nil {
		t.Fatalf("Resolve(/x) = %v: the caller's slice changed the server", got)
	}
}

// TestPickDecidesBeforeRoutes checks Gates.Pick runs before the declared
// routes: it can pick a handler, leave the request to the routes, or say the
// server does not have the service.
func TestPickDecidesBeforeRoutes(t *testing.T) {
	served := ""
	answer := func(name string, path string) *routed {
		return &routed{
			routes: []Route{{Service: name, Owns: onPath(path)}},
			serve:  func(http.ResponseWriter, *http.Request) { served = name },
		}
	}

	declared, named := answer("declared", "/a"), answer("named", "/named")

	gates := testGates()
	gates.Pick = func(r *http.Request) (Handler, bool) {
		switch r.URL.RawQuery {
		case "named":
			return named, true
		case "missing":
			return nil, true
		default:
			return nil, false
		}
	}

	s := MustNew(gates, declared, named)

	for _, tc := range []struct {
		target, want string
		status       int
	}{
		{"/a", "declared", http.StatusOK},
		{"/a?named", "named", http.StatusOK},
		{"/a?missing", "", http.StatusNotImplemented},
	} {
		served = ""

		if w := do(s, t.Context(), http.MethodGet, tc.target); w.Code != tc.status || served != tc.want {
			t.Errorf("GET %s = %d by %q, want %d by %q", tc.target, w.Code, served, tc.status, tc.want)
		}
	}
}

// TestNeverPublic checks a request a normalizer marked needs credentials on a
// public route too.
func TestNeverPublic(t *testing.T) {
	g := &recorder{}
	gates := g.gates()
	gates.Normalizers = []Normalizer{func(r *http.Request) *http.Request { return r.WithContext(NeverPublic(r.Context())) }}

	h := &routed{routes: []Route{{Service: "a", Owns: onPath("/a"), Public: Always}}, serve: func(http.ResponseWriter, *http.Request) {}}
	do(MustNew(gates, h), t.Context(), http.MethodGet, "/a")

	if !slices.Contains(g.steps, "authenticate") {
		t.Errorf("steps = %v, want authenticate among them", g.steps)
	}
}
