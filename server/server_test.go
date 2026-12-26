package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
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

// TestRouterDecidesBeforeRoutes: the service a query call names wins over the
// path it is sent to, a call for a service no handler serves gets the
// not-implemented answer, and a request that names none goes to the routes.
func TestRouterDecidesBeforeRoutes(t *testing.T) {
	served := ""
	answer := func(name string, routes ...Route) *routed {
		return &routed{routes: routes, serve: func(http.ResponseWriter, *http.Request) { served = name }}
	}

	declared := answer("declared", Route{Service: "declared", Match: Match{Template: "/a"}, Owns: func(r *http.Request) bool {
		return !isQueryCall(r) || sigv4.Service(r) == ""
	}})
	named := answer("named", QueryRoutes(QueryAPI{SigningName: "sns", Version: "2010-03-31"}, nil)...)
	s := MustNew(testGates(), declared, named)

	for _, tc := range []struct {
		signedFor, target, want string
		status                  int
	}{
		{"", "/a", "declared", http.StatusOK},
		{"sns", "/a?Action=Publish", "named", http.StatusOK},
		{"sdb", "/a?Action=Select", "", http.StatusNotImplemented},
	} {
		served = ""

		r := httptest.NewRequest(http.MethodGet, tc.target, http.NoBody)
		if tc.signedFor != "" {
			r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/"+tc.signedFor+"/aws4_request")
		}

		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)

		if w.Code != tc.status || served != tc.want {
			t.Errorf("GET %s = %d by %q, want %d by %q", tc.target, w.Code, served, tc.status, tc.want)
		}
	}
}

// TestUnclaimedRequestAnswersNotImplemented: a request no route claims gets the
// not-implemented answer of the cloud's codec.
func TestUnclaimedRequestAnswersNotImplemented(t *testing.T) {
	if w := do(MustNew(testGates(), pathHandler("/x")), t.Context(), http.MethodGet, "/y"); w.Code != http.StatusNotImplemented {
		t.Fatalf("unclaimed request: status %d, want the not-implemented answer", w.Code)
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
