package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type pathHandler string

func (p pathHandler) Matches(r *http.Request) bool { return r.URL.Path == string(p) }

func (pathHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

// namedHandler matches a path; two with the same path differ by name.
type namedHandler struct{ path, name string }

func (h namedHandler) Matches(r *http.Request) bool { return r.URL.Path == h.path }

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

	if got := s.Match(httptest.NewRequest(http.MethodGet, "/a", nil)); got != first {
		t.Fatalf("Match(/a) = %v, want the first /a handler", got)
	}

	if got := s.Match(httptest.NewRequest(http.MethodGet, "/x", nil)); got != nil {
		t.Fatalf("Match(/x) = %v: the caller's slice changed the server", got)
	}
}
