package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/server"
)

type okHandler struct{ match bool }

func (h okHandler) Routes() []server.Route {
	return []server.Route{{Service: "test", Owns: func(*http.Request) bool { return h.match }}}
}

func (okHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

// TestObserversFireAfterHandlerServes pins that SetObserver keeps its original
// signature and still fires, SetHandlerObserver gets the serving handler, and
// neither fires for a request no route claimed.
func TestObserversFireAfterHandlerServes(t *testing.T) {
	h := okHandler{match: true}
	srv := server.MustNew(server.Gates{Cloud: "aws"}, h)

	var plain, withHandler int

	var gotHandler server.Handler

	srv.SetObserver(func(*http.Request) { plain++ })
	srv.SetHandlerObserver(func(sh server.Handler, _ *http.Request) {
		withHandler++
		gotHandler = sh
	})

	srv.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))

	if plain != 1 || withHandler != 1 || gotHandler != server.Handler(h) {
		t.Fatalf("plain=%d withHandler=%d handler=%v", plain, withHandler, gotHandler)
	}

	miss := server.MustNew(server.Gates{Cloud: "aws"}, okHandler{})
	miss.SetObserver(func(*http.Request) { plain++ })
	miss.SetHandlerObserver(func(server.Handler, *http.Request) { withHandler++ })
	miss.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))

	if plain != 1 || withHandler != 1 {
		t.Fatalf("observers fired for an unmatched request: plain=%d withHandler=%d", plain, withHandler)
	}
}
