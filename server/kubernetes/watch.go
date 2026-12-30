package kubernetes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// queryTrue is the value clients pass to turn a watch option on.
const queryTrue = "true"

// asksWatch reports a request that upgrades a list into a watch stream.
func asksWatch(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Query().Get("watch") == queryTrue
}

// serveWatch streams a watch. It reports false, having written nothing, when
// the engine serves no watch for the request, which then is a get or a list.
func (h *Handler) serveWatch(w http.ResponseWriter, r *http.Request, uid string, req *k8s.Request) bool {
	watchReq := *req
	watchReq.Verb = k8s.VerbWatch

	ctx, cancel := wire.UntilShutdown(r.Context())
	defer cancel()

	watch, err := h.api.Watch(ctx, uid, watchReq)
	if errors.Is(err, k8s.ErrNotWatched) {
		return false
	}

	if err != nil {
		k8sstatus.WriteError(w, err)

		return true
	}

	defer watch.Close()

	streamWatch(w, r, watch)

	return true
}

// streamWatch writes the events of a watch as they come, one JSON object per
// line and per chunk, until the watch ends or the client is gone.
func streamWatch(w http.ResponseWriter, r *http.Request, watch k8s.Watch) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		k8sstatus.WriteError(w, cerrors.New(cerrors.Internal, "watch requires a flushable ResponseWriter"))

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.WriteHeader(http.StatusOK)
	// Send the headers now, as kube-apiserver does. Otherwise a watch with
	// nothing to replay (a resume, or an empty collection) leaves the client
	// blocked in its request until the first event happens to arrive.
	flusher.Flush()

	enc := json.NewEncoder(w)
	table := newWatchTable(r, watch)

	for {
		ev, open := watch.Next()
		if !open || enc.Encode(watchEvent{Type: ev.Type, Object: table.present(&ev)}) != nil {
			return
		}

		flusher.Flush()
	}
}

// watchEvent is the wire shape of an event.
type watchEvent struct {
	Type   string `json:"type"`
	Object any    `json:"object"`
}

// watchObject returns the value to encode for the object of an event. Kinds
// without a Go type are published as unstructured.Unstructured by value, whose
// MarshalJSON has a pointer receiver: encoding the value would emit its Go
// field ({"Object":{...}}), which client-go rejects with "Object 'Kind' is
// missing".
func watchObject(obj any) any {
	if u, ok := obj.(unstructured.Unstructured); ok {
		return u.UnstructuredContent()
	}

	return obj
}

// watchTable converts watch event objects into meta.k8s.io/v1 Tables the way
// kube-apiserver does for an Accept of as=Table: one row per event, with the
// column definitions sent only on the first event. Status objects (ERROR
// events) pass through untouched. Used by a single streaming goroutine.
type watchTable struct {
	view        *tableView
	sentHeaders bool
}

// newWatchTable returns the Table presenter for a watch, or nil when the
// client did not ask for Table output.
func newWatchTable(r *http.Request, watch k8s.Watch) *watchTable {
	view := negotiateTable(r, watch.Kind())
	if view == nil {
		return nil
	}

	return &watchTable{view: view}
}

// present returns the object of ev ready for the wire: as it is without a
// Table request or for an ERROR event, else a one-row Table.
func (wt *watchTable) present(ev *k8s.Event) any {
	if wt == nil || ev.Type == k8s.EventError {
		return watchObject(ev.Object)
	}

	u, err := asUnstructured(ev.Object)
	if err != nil {
		return watchObject(ev.Object)
	}

	// The apiserver embeds only metadata for the initial-events-end bookmark.
	view := *wt.view
	if _, ok := u.GetAnnotations()[metav1.InitialEventsAnnotationKey]; ok {
		view.mode = includeObjectMetadata
	}

	table := &metav1.Table{
		TypeMeta: metav1.TypeMeta{Kind: kindTable, APIVersion: tableAPIVersion},
		ListMeta: metav1.ListMeta{ResourceVersion: u.GetResourceVersion()},
		Rows:     []metav1.TableRow{view.row(u, ev.At)},
	}

	if !wt.sentHeaders {
		table.ColumnDefinitions = view.proj.columns
		wt.sentHeaders = true
	}

	return table
}

// watchTimeout reads timeoutSeconds. A malformed value sets no limit.
func watchTimeout(v string) int64 {
	secs, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}

	return secs
}
