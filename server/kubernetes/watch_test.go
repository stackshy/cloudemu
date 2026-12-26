package kubernetes

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// endlessWatch sends the same event for ever and counts how often.
type endlessWatch struct{ sent int }

func (*endlessWatch) Kind() schema.GroupKind { return schema.GroupKind{Kind: "Node"} }
func (*endlessWatch) Close()                 {}
func (w *endlessWatch) Next() (k8s.Event, bool) {
	w.sent++

	return k8s.Event{Type: k8s.EventAdded, Object: "x", At: time.Unix(0, 0)}, true
}

// plainWriter is a ResponseWriter without http.Flusher.
type plainWriter struct{ http.ResponseWriter }

// failingWriter is a flushable ResponseWriter whose client is gone.
type failingWriter struct{ *httptest.ResponseRecorder }

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("client is gone") }

func TestStreamWatch_NoFlusher500s(t *testing.T) {
	rec := httptest.NewRecorder()
	watch := &endlessWatch{}

	streamWatch(plainWriter{rec}, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), watch)

	if rec.Code != http.StatusInternalServerError || watch.sent != 0 {
		t.Fatalf("status %d after %d events, want 500 and none", rec.Code, watch.sent)
	}
}

func TestStreamWatch_WriteErrorEnds(t *testing.T) {
	watch := &endlessWatch{}

	streamWatch(failingWriter{httptest.NewRecorder()}, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), watch)

	if watch.sent != 1 {
		t.Fatalf("read %d events after the client was gone, want 1", watch.sent)
	}
}

// An unstructured.Unstructured value (how registry kinds publish) must encode
// as the resource JSON itself, not as its Go field {"Object":{...}}.
func TestWatchObject_UnstructuredValueEncodesAsResource(t *testing.T) {
	node := unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node", "metadata": map[string]any{"name": "n"},
	}}

	b, err := json.Marshal(watchEvent{Type: k8s.EventAdded, Object: watchObject(node)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	want := `{"type":"ADDED","object":{"apiVersion":"v1","kind":"Node","metadata":{"name":"n"}}}`
	if string(b) != want {
		t.Fatalf("event JSON:\n got %s\nwant %s", b, want)
	}
}

func TestQueryOptions_Watch(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  k8s.Options
	}{
		{"", k8s.Options{}},
		{"resourceVersion=15&allowWatchBookmarks=true", k8s.Options{ResourceVersion: "15", AllowWatchBookmarks: true}},
		{"sendInitialEvents=true&timeoutSeconds=7", k8s.Options{SendInitialEvents: true, TimeoutSeconds: 7}},
		{"sendInitialEvents=1&timeoutSeconds=x", k8s.Options{}},
	} {
		got := queryOptions(httptest.NewRequest(http.MethodGet, "/x?"+tc.query, http.NoBody))
		if got.ResourceVersion != tc.want.ResourceVersion || got.SendInitialEvents != tc.want.SendInitialEvents ||
			got.AllowWatchBookmarks != tc.want.AllowWatchBookmarks || got.TimeoutSeconds != tc.want.TimeoutSeconds {
			t.Errorf("%q = %+v, want %+v", tc.query, got, tc.want)
		}
	}
}
