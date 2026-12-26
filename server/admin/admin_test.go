package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/server/admin"
)

func handler(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
}

func TestBackendSwap(t *testing.T) {
	b := admin.NewBackend(handler("first"))

	if got := do(t, b, http.MethodGet, "/"); got != "first" {
		t.Fatalf("before swap = %q, want first", got)
	}

	b.Swap(handler("second"))
	if got := do(t, b, http.MethodGet, "/"); got != "second" {
		t.Fatalf("after swap = %q, want second", got)
	}
}

// TestBackendConcurrentSwap exercises the hot-swap under the race detector:
// many readers serving while a writer swaps the handler must never race.
func TestBackendConcurrentSwap(t *testing.T) {
	b := admin.NewBackend(handler("a"))
	done := make(chan struct{})
	var wg sync.WaitGroup

	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					_ = do(t, b, http.MethodGet, "/")
				}
			}
		}()
	}
	for i := range 200 {
		b.Swap(handler(string(rune('a' + i%26))))
	}
	close(done)
	wg.Wait()
}

func TestControlReset(t *testing.T) {
	resets := 0
	b := admin.NewBackend(handler("backend"))
	c := admin.NewControl(b, func() ([]string, error) { resets++; b.Swap(handler("rebuilt")); return nil, nil }, nil, nil, nil, nil)

	// Non-control paths pass through to the backend.
	if got := do(t, c, http.MethodGet, "/some/aws/request"); got != "backend" {
		t.Fatalf("passthrough = %q, want backend", got)
	}

	// POST /_cloudemu/reset runs the reset and swaps the backend.
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, admin.Prefix+"reset", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d, want 200", rec.Code)
	}
	if resets != 1 {
		t.Fatalf("reset ran %d times, want 1", resets)
	}
	if got := do(t, c, http.MethodGet, "/some/aws/request"); got != "rebuilt" {
		t.Fatalf("after reset the backend = %q, want rebuilt", got)
	}
}

func TestControlRoutes(t *testing.T) {
	b := admin.NewBackend(handler("backend"))
	c := admin.NewControl(b, func() ([]string, error) { return nil, nil }, nil, nil, nil, nil) // nil seed → seed endpoint disabled

	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, admin.Prefix + "reset", http.StatusMethodNotAllowed}, // reset is POST-only
		{http.MethodGet, admin.Prefix + "health", http.StatusOK},              //
		{http.MethodGet, admin.Prefix + "seed", http.StatusMethodNotAllowed},  // seed is POST-only
		{http.MethodPost, admin.Prefix + "seed", http.StatusNotImplemented},   // nil seed → 501
		{http.MethodGet, admin.Prefix + "bogus", http.StatusNotFound},         //
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		c.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

// TestControlHealthCheck: health is 503 with the check's fields while it
// reports a problem, and 200 again once it reports none.
func TestControlHealthCheck(t *testing.T) {
	var problem map[string]any

	c := admin.NewControl(admin.NewBackend(handler("backend")), func() ([]string, error) { return nil, nil }, nil, nil, nil, nil)
	c.SetHealthCheck(func() (map[string]any, bool) { return problem, problem == nil })

	problem = map[string]any{"stateFile": "/data/state.json", "error": "read-only file system"}

	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, admin.Prefix+"health", nil))

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}

	if rec.Code != http.StatusServiceUnavailable || body["status"] != "unhealthy" ||
		body["stateFile"] != "/data/state.json" || body["error"] != "read-only file system" {
		t.Fatalf("health with a problem = %d %s, want 503 naming the state file and the error", rec.Code, rec.Body)
	}

	problem = nil
	rec = httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, admin.Prefix+"health", nil))

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("health without a problem = %d %s, want 200 ok", rec.Code, rec.Body)
	}
}

func TestControlSeed(t *testing.T) {
	var gotFixture string
	b := admin.NewBackend(handler("backend"))
	c := admin.NewControl(b, func() ([]string, error) { return nil, nil }, func(_ context.Context, fixture []byte) (int, error) {
		gotFixture = string(fixture)
		return 4, nil
	}, nil, nil, nil)

	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, admin.Prefix+"seed", strings.NewReader(`{"buckets":[]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("seed status = %d, want 200", rec.Code)
	}
	if gotFixture != `{"buckets":[]}` {
		t.Fatalf("seed received fixture %q", gotFixture)
	}
	if !strings.Contains(rec.Body.String(), `"applied":4`) {
		t.Fatalf("seed body = %s, want applied:4", rec.Body.String())
	}

	// A seeder error surfaces as 400.
	cErr := admin.NewControl(b, func() ([]string, error) { return nil, nil }, func(context.Context, []byte) (int, error) {
		return 0, errFixture
	}, nil, nil, nil)
	rec = httptest.NewRecorder()
	cErr.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, admin.Prefix+"seed", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("seed error status = %d, want 400", rec.Code)
	}
}

func TestControlSnapshot(t *testing.T) {
	b := admin.NewBackend(handler("backend"))

	var restored string
	c := admin.NewControl(b, func() ([]string, error) { return nil, nil }, nil,
		bundle(`{"schemaVersion":1}`),
		func(r io.Reader) ([]string, error) {
			body, err := io.ReadAll(r)
			restored = string(body)

			return []string{"a pool still runs"}, err
		},
		nil,
	)

	// GET returns the snapshot bytes verbatim.
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, admin.Prefix+"snapshot", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"schemaVersion":1}` {
		t.Fatalf("GET snapshot = %d %q", rec.Code, rec.Body.String())
	}

	// POST hands the body to restore.
	rec = httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, admin.Prefix+"snapshot", strings.NewReader(`{"schemaVersion":1}`)))
	if rec.Code != http.StatusOK || restored != `{"schemaVersion":1}` {
		t.Fatalf("POST snapshot = %d, restored %q", rec.Code, restored)
	}

	if want := `{"status":"restored","warnings":["a pool still runs"]}`; strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("POST snapshot = %s, want %s", rec.Body, want)
	}

	// With nil snapshot/restore the endpoint is disabled (501).
	off := admin.NewControl(b, func() ([]string, error) { return nil, nil }, nil, nil, nil, nil)
	rec = httptest.NewRecorder()
	off.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, admin.Prefix+"snapshot", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("disabled snapshot = %d, want 501", rec.Code)
	}
}

// bundle is a SnapshotFunc of a fixed body.
func bundle(body string) admin.SnapshotFunc {
	return func(context.Context, string) (func(io.Writer) error, error) {
		return func(w io.Writer) error {
			_, err := io.WriteString(w, body)

			return err
		}, nil
	}
}

// TestControlSnapshotStream: the name of the query reaches the snapshot, one
// that cannot be taken is an error answer, and one that breaks off halfway
// breaks the connection, so no client takes it for a whole one.
func TestControlSnapshotStream(t *testing.T) {
	var taken, broken error

	name := ""
	c := admin.NewControl(admin.NewBackend(handler("backend")), func() ([]string, error) { return nil, nil }, nil,
		func(_ context.Context, n string) (func(io.Writer) error, error) {
			name = n

			return func(w io.Writer) error {
				_, _ = io.WriteString(w, strings.Repeat("x", 1<<20))

				return broken
			}, taken
		},
		func(io.Reader) ([]string, error) { return nil, nil }, nil)

	srv := httptest.NewServer(c)
	defer srv.Close()

	get := func() (int, int, error) {
		resp, err := srv.Client().Get(srv.URL + admin.Prefix + "snapshot?name=nightly")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		b, err := io.ReadAll(resp.Body)

		return resp.StatusCode, len(b), err
	}

	if code, n, err := get(); code != http.StatusOK || n != 1<<20 || err != nil || name != "nightly" {
		t.Fatalf("snapshot = %d, %d bytes, %v, name %q; want 200, 1 MiB and the name", code, n, err, name)
	}

	broken = errors.New("disk full")
	if _, _, err := get(); err == nil {
		t.Fatal("a snapshot that broke off halfway reads as a whole one")
	}

	taken = errors.New("no state")
	if code, _, _ := get(); code != http.StatusInternalServerError {
		t.Fatalf("a snapshot that cannot be taken = %d, want 500", code)
	}
}

func TestControlExtraHandler(t *testing.T) {
	b := admin.NewBackend(handler("backend"))

	extra := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("extra:" + r.URL.Path))
	})
	c := admin.NewControl(b, func() ([]string, error) { return nil, nil }, nil, nil, nil, extra)

	// An unknown control path is delegated to the extra handler.
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, admin.Prefix+"net/can-connect", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "net/can-connect") {
		t.Fatalf("extra delegation = %d %q", rec.Code, rec.Body.String())
	}

	// With no extra handler, an unknown control path is still a 404.
	c2 := admin.NewControl(b, func() ([]string, error) { return nil, nil }, nil, nil, nil, nil)
	rec = httptest.NewRecorder()
	c2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, admin.Prefix+"unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil extra unknown path = %d, want 404", rec.Code)
	}
}

var errFixture = fmt.Errorf("bad fixture")

func do(t *testing.T, h http.Handler, method, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Body.String()
}

// TestControlInstallErrors: a snapshot that does not load answers 400 with
// every failure, and one that meets busy writers 503 with Retry-After, on
// restore and on reset.
func TestControlInstallErrors(t *testing.T) {
	busy := &snapshot.BusyError{Writers: []snapshot.Writer{{Label: "PutObject"}}}
	bad := fmt.Errorf("wrapped: %w", &persist.RestoreError{Failures: []error{errors.New("aws/s3: bad"), errors.New("gcp/ghost: unknown")}})

	for _, tc := range []struct {
		endpoint string
		err      error
		status   int
		retry    string
		want     string
	}{
		{"snapshot", bad, http.StatusBadRequest, "", `"failures":["aws/s3: bad","gcp/ghost: unknown"]`},
		{"snapshot", busy, http.StatusServiceUnavailable, "1", "PutObject"},
		{"snapshot", errors.New("not a snapshot"), http.StatusBadRequest, "", "not a snapshot"},
		{"reset", busy, http.StatusServiceUnavailable, "1", "PutObject"},
		{"reset", errors.New("no build"), http.StatusInternalServerError, "", "no build"},
	} {
		c := admin.NewControl(admin.NewBackend(handler("backend")), func() ([]string, error) { return nil, tc.err }, nil,
			bundle(""), func(io.Reader) ([]string, error) { return nil, tc.err }, nil)
		rec := httptest.NewRecorder()
		c.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, admin.Prefix+tc.endpoint, strings.NewReader("{}")))

		if rec.Code != tc.status || rec.Header().Get("Retry-After") != tc.retry || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s with %v = %d, Retry-After %q: %s; want %d, %q and %s",
				tc.endpoint, tc.err, rec.Code, rec.Header().Get("Retry-After"), rec.Body, tc.status, tc.retry, tc.want)
		}
	}
}
