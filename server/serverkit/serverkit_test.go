package serverkit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

func newTestApp(t *testing.T, cfg Config) *App {
	t.Helper()
	if cfg.Out == nil {
		cfg.Out = io.Discard
	}
	app, err := New(&cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return app
}

// TestEnginesKeptOnResetAndRestore: a rebuild swap, on /_cloudemu/reset and
// on the snapshot restore path, keeps the engines running and empties them
// with ResetEngine. Only shutdown closes them.
func TestEnginesKeptOnResetAndRestore(t *testing.T) {
	var rec enginetest.Recorder

	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Engines:   Engines{Cache: rec.Cache()},
		Out:       io.Discard,
	})

	// New's initial build has no predecessor to reset.
	if calls := rec.Calls(); len(calls) != 0 {
		t.Fatalf("after New: engine calls %v, want none", calls)
	}

	if err := app.Rebuild(); err != nil {
		t.Fatal(err)
	}

	if got := rec.Calls(); len(got) != 1 || got[0] != "cache.ResetEngine" {
		t.Fatalf("after reset: engine calls %v, want [cache.ResetEngine]", got)
	}

	// A snapshot restore also rebuilds to empty, so it resets too.
	snap := persist.Snapshot{Format: persist.Format, FormatVersion: persist.FormatVersion}
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.restore(body); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if n, closed := rec.Count("cache.ResetEngine"), rec.Count("cache.Close"); n != 2 || closed != 0 {
		t.Fatalf("after restore: ResetEngine %d, Close %d; want 2 and 0", n, closed)
	}
}

// TestResetClearsFaults: a reset ends injected errors and chaos scenarios with
// the state they were set for. A restore and a rewind replace provider state
// only, and work while a fault fails every call; the saved state holds none.
func TestResetClearsFaults(t *testing.T) {
	_, h := timeTravelApp(t)

	do := func(method, path, body string) string {
		t.Helper()

		rec := ttDo(t, h, method, "/_cloudemu/"+path, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}

		return strings.TrimSpace(rec.Body.String())
	}

	faults := func() string { return do(http.MethodGet, "inject", "") + do(http.MethodGet, "chaos", "") }
	none := faults()

	do(http.MethodPost, "seed", `{"buckets":[{"name":"kept"}]}`)
	do(http.MethodPost, "inject", `{"cloud":"aws","code":"Internal","message":"fault-marker"}`)
	do(http.MethodPost, "chaos", `{"scenario":"outage","cloud":"aws","duration":"1h"}`)

	set := faults()

	do(http.MethodPost, "snapshot/v1", "")
	saved := do(http.MethodGet, "snapshot", "")

	if strings.Contains(saved, "fault-marker") {
		t.Error("the snapshot holds the injected rule")
	}

	do(http.MethodPost, "snapshot/v1/rewind", "")
	do(http.MethodPost, "snapshot", saved)

	if got := faults(); got != set {
		t.Errorf("after rewind and restore: faults %s, want %s", got, set)
	}

	if !strings.Contains(do(http.MethodGet, "snapshot", ""), "kept") {
		t.Error("the bucket did not survive the restore under the outage")
	}

	do(http.MethodPost, "reset", "")

	if got := faults(); got != none {
		t.Errorf("after reset: faults %s, want %s", got, none)
	}
}

// TestRestoreIsDestructive locks the documented semantic: restore wipes to empty
// before loading (no staging swap), so state present before the restore and
// absent from the posted snapshot is gone afterwards.
func TestRestoreIsDestructive(t *testing.T) {
	ctx := context.Background()
	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Out:       io.Discard,
	})

	// Seed a bucket into the running provider.
	if err := app.backend("aws").Seed.Storage.CreateBucket(ctx, "pre-existing"); err != nil {
		t.Fatalf("seed bucket: %v", err)
	}
	if b, _ := app.backend("aws").Seed.Storage.ListBuckets(ctx); len(b) != 1 {
		t.Fatalf("precondition: want 1 bucket, got %d", len(b))
	}

	// Restore an empty (but schema-valid) snapshot: the wipe must remove the
	// pre-existing bucket.
	snap := persist.Snapshot{Format: persist.Format, FormatVersion: persist.FormatVersion}
	body, _ := json.Marshal(snap)
	if err := app.restore(body); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// After the destructive restore the store is empty, and targets point at the
	// freshly-rebuilt provider.
	buckets, err := app.backend("aws").Seed.Storage.ListBuckets(ctx)
	if err != nil {
		t.Fatalf("list after restore: %v", err)
	}
	if len(buckets) != 0 {
		t.Fatalf("after destructive restore: %d buckets, want 0 (wiped)", len(buckets))
	}
}

// TestSnapshotOnShutdownBeforeClose asserts the shutdown ordering: the
// persistence snapshot is written while the providers are still live, and the
// providers are closed only afterwards. A snapshot that captured the seeded
// bucket AND a provider Close that fired both being true proves the snapshot ran
// before teardown (engines readable at snapshot time).
func TestSnapshotOnShutdownBeforeClose(t *testing.T) {
	ctx := context.Background()
	stateFile := filepath.Join(t.TempDir(), "state.json")

	var rec enginetest.Recorder

	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Persist:   true,
		StateFile: stateFile,
		Engines:   Engines{Cache: rec.Cache()},
		Out:       io.Discard,
	})

	if err := app.backend("aws").Seed.Storage.CreateBucket(ctx, "keep-me"); err != nil {
		t.Fatalf("seed bucket: %v", err)
	}

	// Serve until the context is cancelled, then it shuts down (snapshot, then
	// close).
	sctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := app.Serve(sctx); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	// The snapshot was written and holds the seeded bucket, so it ran while the
	// provider was still live.
	data, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	if !strings.Contains(string(data), "keep-me") {
		t.Fatalf("snapshot missing seeded bucket; state=%s", data)
	}
	// And the engine was closed once, after the save.
	if got := rec.Count("cache.Close"); got != 1 {
		t.Fatalf("engine closed %d times on shutdown, want 1", got)
	}
}

// TestDangerWarning covers the non-loopback admin warning gate.
func TestDangerWarning(t *testing.T) {
	if w := dangerWarning(&Config{Admin: true, Host: "0.0.0.0"}); w == "" {
		t.Fatal("non-loopback admin host: want a warning, got none")
	}
	if w := dangerWarning(&Config{Admin: true, Host: "127.0.0.1"}); w != "" {
		t.Fatalf("loopback admin host: want no warning, got %q", w)
	}
	if w := dangerWarning(&Config{Admin: false, Host: "0.0.0.0"}); w != "" {
		t.Fatalf("admin off: want no warning, got %q", w)
	}
}

// TestSeedNilReturns501 checks the admin wiring: a backend fronted without a
// seed function (as the Kubernetes listener is) answers /_cloudemu/seed with 501.
func TestSeedNilReturns501(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Out:       io.Discard,
	})

	h := app.handlerFor(app.backends["aws"], nil) // nil seedFn, like the k8s port
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_cloudemu/seed", strings.NewReader("{}")))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("seed with nil seedFn = %d, want 501", rec.Code)
	}
}

// TestSeedBodyCapReturns413 checks the 32 MiB fixture cap is enforced through the
// assembled control plane.
func TestSeedBodyCapReturns413(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Out:       io.Discard,
	})

	const overCap = (32 << 20) + 1 // one byte past the 32 MiB cap
	body := bytes.NewReader(make([]byte, overCap))

	h := app.handlerFor(app.backends["aws"], app.seedFor("aws"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_cloudemu/seed", body))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized fixture = %d, want 413", rec.Code)
	}
}

// TestAWSHealthUnaffectedByUnknownOperationWriter checks the control plane is
// still served ahead of the AWS mux, whose unmatched requests now answer with
// protocol error envelopes.
func TestAWSHealthUnaffectedByUnknownOperationWriter(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Out:       io.Discard,
	})

	h := app.handlerFor(app.backends["aws"], nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/health", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("health = %d, want 200", rec.Code)
	}
}
