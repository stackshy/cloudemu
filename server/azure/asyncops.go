package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// maxTrackedOperations bounds the registry; the oldest entries are dropped
// first. A poll for an operation older than this reads as unknown.
const maxTrackedOperations = 50000

// opPollSegments are the path segments of ARM operation-status URLs.
func opPollSegments() []string {
	return []string{"/operationstatuses/", "/operationresults/", "/asyncoperations/"}
}

// asyncOps remembers every operation-status URL the server handed out in a
// Location, Azure-AsyncOperation or Operation-Location header, with its issue
// time. It wraps the dispatcher to note them, and its poll hook runs inside it.
type asyncOps struct {
	next  http.Handler
	clock config.Clock

	mu    sync.Mutex
	seen  map[string]time.Time
	order []string
}

func newAsyncOps(next http.Handler, clock config.Clock) *asyncOps {
	return &asyncOps{next: next, clock: clock, seen: map[string]time.Time{}}
}

func isOpPoll(path string) bool {
	lower := strings.ToLower(path)

	for _, seg := range opPollSegments() {
		if strings.Contains(lower, seg) {
			return true
		}
	}

	return false
}

// opKey normalizes an operation path. Repeated slashes collapse, as ARM
// ignores them: a client that joins an endpoint ending in "/" with the issued
// path polls "//subscriptions/...".
func opKey(path string) string {
	key := strings.ToLower(strings.TrimRight(path, "/"))
	for strings.Contains(key, "//") {
		key = strings.ReplaceAll(key, "//", "/")
	}

	return key
}

// poll is the pre-dispatch hook for operation-status URLs. A GET of one nobody
// issued answers 404, as ARM does for an unknown or expired operation, instead
// of reporting Succeeded; a known one reaches its handler with the issue time
// in the request context. It runs after the auth gate, so a caller without a
// token gets the 401 every other route answers.
func (a *asyncOps) poll(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if r.Method != http.MethodGet || !isOpPoll(r.URL.Path) {
		return r, true
	}

	start, ok := a.lookup(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound",
			"The async operation '"+r.URL.Path+"' could not be found.")

		return r, false
	}

	return r.WithContext(azurearm.WithOperationStart(r.Context(), start)), true
}

func (a *asyncOps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		a.next.ServeHTTP(w, r)
		return
	}

	rec := &opRecorder{ResponseWriter: w, ops: a}
	a.next.ServeHTTP(rec, r)
	// A handler that writes a body without calling WriteHeader sends an
	// implicit 200 the wrapper never sees; its headers are still readable here.
	rec.note()
}

func (a *asyncOps) lookup(path string) (time.Time, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	t, ok := a.seen[opKey(path)]

	return t, ok
}

func (a *asyncOps) record(header http.Header) {
	for _, name := range []string{"Location", "Azure-AsyncOperation", "Operation-Location"} {
		// Some handlers assign Azure-AsyncOperation straight into the map to
		// keep ARM's spelling, which Header.Get's canonical form does not see.
		raw := header.Get(name)
		if v := header[name]; raw == "" && len(v) > 0 {
			raw = v[0]
		}

		if raw == "" {
			continue
		}

		u, err := url.Parse(raw)
		if err != nil || !isOpPoll(u.Path) {
			continue
		}

		a.add(u.Path)
	}
}

func (a *asyncOps) add(path string) {
	key := opKey(path)
	now := a.clock.Now().UTC()

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.seen[key]; ok {
		return
	}

	if len(a.order) >= maxTrackedOperations {
		delete(a.seen, a.order[0])
		a.order = a.order[1:]
	}

	a.seen[key] = now
	a.order = append(a.order, key)
}

// opRecorder notes the operation URLs of a response when its status line is
// written. It deliberately has no Write method: body bytes go straight to the
// underlying writer through the embedded interface.
type opRecorder struct {
	http.ResponseWriter
	ops  *asyncOps
	done bool
}

func (o *opRecorder) WriteHeader(code int) {
	o.note()
	o.ResponseWriter.WriteHeader(code)
}

func (o *opRecorder) note() {
	if o.done {
		return
	}

	o.done = true
	o.ops.record(o.Header())
}

// Flush keeps streaming responses working through the wrapper.
func (o *opRecorder) Flush() {
	o.note()

	if f, ok := o.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (o *opRecorder) Unwrap() http.ResponseWriter { return o.ResponseWriter }

// persistedOp is one registry entry in a snapshot.
type persistedOp struct {
	Path string    `json:"path"`
	At   time.Time `json:"at"`
}

// ExportState captures the registry, oldest first, so a poll for an operation
// issued before a snapshot still finds it after the restore.
func (a *asyncOps) ExportState(_ bool) (json.RawMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	out := make([]persistedOp, 0, len(a.order))
	for _, k := range a.order {
		out = append(out, persistedOp{Path: k, At: a.seen[k]})
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("asyncops: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces the registry with the exported entries, keeping the
// newest maxTrackedOperations.
func (a *asyncOps) ImportState(raw json.RawMessage) error {
	var in []persistedOp
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("asyncops: import: %w", err)
	}

	if len(in) > maxTrackedOperations {
		in = in[len(in)-maxTrackedOperations:]
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.seen = make(map[string]time.Time, len(in))
	a.order = make([]string, 0, len(in))

	for _, op := range in {
		a.seen[op.Path] = op.At
		a.order = append(a.order, op.Path)
	}

	return nil
}
