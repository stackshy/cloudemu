package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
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

func TestNewRejectsBadGates(t *testing.T) {
	tests := []struct {
		name    string
		gates   Gates
		hs      []Handler
		wantErr error
	}{
		{name: "no cloud", gates: Gates{}, hs: []Handler{pathHandler("/a")}, wantErr: errNoCloud},
		{name: "nil handler", gates: Gates{Cloud: "aws"}, hs: []Handler{pathHandler("/a"), nil}, wantErr: errNilHandler},
		{name: "no routes", gates: Gates{Cloud: "aws"}, hs: []Handler{noRoutes{}}, wantErr: ErrBadRoute},
		{name: "no handlers", gates: Gates{Cloud: "aws"}},
		{name: "handlers", gates: Gates{Cloud: "aws"}, hs: []Handler{pathHandler("/a"), pathHandler("/b")}},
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
	s := MustNew(Gates{Cloud: "aws"}, hs...)

	hs[0] = pathHandler("/x")

	if _, _, got := s.Resolve(httptest.NewRequest(http.MethodGet, "/a", nil)); got != first {
		t.Fatalf("Resolve(/a) = %v, want the first /a handler", got)
	}

	if _, _, got := s.Resolve(httptest.NewRequest(http.MethodGet, "/x", nil)); got != nil {
		t.Fatalf("Resolve(/x) = %v: the caller's slice changed the server", got)
	}
}

// TestRouterDecidesBeforeRoutes: the choice of the hook of SetRouter wins over
// the declared routes, a decided nil gets the not-implemented answer, and an
// undecided request goes to the routes.
func TestRouterDecidesBeforeRoutes(t *testing.T) {
	claimed, routed := pathHandler("/x"), pathHandler("/routed")

	srv := MustNew(Gates{Cloud: "aws"}, claimed)
	srv.SetNotImplemented(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	srv.SetRouter(func(r *http.Request) (Handler, bool) {
		switch r.URL.Query().Get("route") {
		case "to":
			return routed, true
		case "none":
			return nil, true
		}

		return nil, false
	})

	cases := []struct {
		target string
		want   Handler
	}{
		{"/x?route=to", routed},
		{"/x?route=none", nil},
		{"/x", claimed},
		{"/y", nil},
	}

	for _, tc := range cases {
		if _, _, got := srv.Resolve(httptest.NewRequest(http.MethodGet, tc.target, nil)); got != tc.want {
			t.Errorf("%s: Resolve = %v, want %v", tc.target, got, tc.want)
		}
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x?route=none", nil))

	if rec.Code != http.StatusTeapot {
		t.Fatalf("decided nil: status %d, want the not-implemented answer", rec.Code)
	}

	srv.SetRouter(nil)

	if _, _, got := srv.Resolve(httptest.NewRequest(http.MethodGet, "/x?route=none", nil)); got != Handler(claimed) {
		t.Fatalf("after SetRouter(nil): Resolve = %v, want the claiming handler", got)
	}
}

// funcHandler serves the path /f.
type funcHandler func(w http.ResponseWriter, r *http.Request)

func (funcHandler) Routes() []Route { return pathRoutes("/f") }

func (f funcHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) { f(w, r) }

// TestServeHTTPInstallsSlot: the handler and the pre-dispatch hook of a
// request share one empty operation slot, and a request dispatched inside it
// gets its own, whose operation does not reach the outer reply.
func TestServeHTTPInstallsSlot(t *testing.T) {
	var (
		srv   *Server
		slots []*opdriver.Slot
	)

	srv = MustNew(Gates{Cloud: "azure"}, funcHandler(func(w http.ResponseWriter, r *http.Request) {
		slot := opdriver.SlotFrom(r.Context())
		slots = append(slots, slot)

		if r.Method == http.MethodPut {
			slot.Fill(opdriver.Operation{Name: "inner"})
			return
		}

		inner := httptest.NewRequest(http.MethodPut, "/f", nil).WithContext(r.Context())
		srv.ServeHTTP(httptest.NewRecorder(), inner)

		if op, ok := slot.Operation(); ok {
			t.Errorf("the inner request filled the outer slot with %q", op.Name)
		}
	}))

	var gate *opdriver.Slot

	srv.SetPreDispatch(func(_ http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if r.Method == http.MethodGet {
			gate = opdriver.SlotFrom(r.Context())
		}

		return r, true
	})

	srv.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/f", nil))

	if len(slots) != 2 || slots[0] == nil || slots[1] == nil || slots[0] == slots[1] {
		t.Fatalf("slots = %v, want one for each of the two requests", slots)
	}

	if gate != slots[0] {
		t.Error("the pre-dispatch hook and the handler have different slots")
	}

	if op, ok := slots[1].Operation(); !ok || op.Name != "inner" {
		t.Errorf("inner slot = %q, %v, want the inner operation", op.Name, ok)
	}
}
