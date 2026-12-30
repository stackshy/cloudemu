package wire_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

type noter struct {
	http.ResponseWriter
	code, message string
}

func (n *noter) NoteError(code, message string) { n.code, n.message = code, message }

type unwrapper struct{ http.ResponseWriter }

func (u unwrapper) Unwrap() http.ResponseWriter { return u.ResponseWriter }

func TestNoteError(t *testing.T) {
	n := &noter{ResponseWriter: httptest.NewRecorder()}

	wire.NoteError(unwrapper{unwrapper{n}}, "NOT_FOUND", "gone")

	if n.code != "NOT_FOUND" || n.message != "gone" {
		t.Fatalf("noted %q %q through two wrappers, want NOT_FOUND gone", n.code, n.message)
	}

	// A writer without a noter is left alone.
	wire.NoteError(httptest.NewRecorder(), "NOT_FOUND", "gone")
	wire.NoteError(nil, "NOT_FOUND", "gone")
}
