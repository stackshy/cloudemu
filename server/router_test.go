package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestRouterDecidesBeforeMatches: a router's choice wins over the handlers'
// Matches, a decided nil gets the not-implemented answer, and an undecided
// request goes to the handlers in order.
func TestRouterDecidesBeforeMatches(t *testing.T) {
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
		if got := srv.Match(httptest.NewRequest(http.MethodGet, tc.target, nil)); got != tc.want {
			t.Errorf("%s: Match = %v, want %v", tc.target, got, tc.want)
		}
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x?route=none", nil))

	if rec.Code != http.StatusTeapot {
		t.Fatalf("decided nil: status %d, want the not-implemented answer", rec.Code)
	}

	srv.SetRouter(nil)

	if got := srv.Match(httptest.NewRequest(http.MethodGet, "/x?route=none", nil)); got != Handler(claimed) {
		t.Fatalf("after SetRouter(nil): Match = %v, want the claiming handler", got)
	}
}
