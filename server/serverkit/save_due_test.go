package serverkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
)

// TestBackgroundWorkMakesSaveDue: a job of a delivery pool writes after the
// request that started it, so the end of the job makes a save due.
func TestBackgroundWorkMakesSaveDue(t *testing.T) {
	app := newTestApp(t, *persistConfig(filepath.Join(t.TempDir(), "state.json")))
	pool := lifecycle.NewPool(config.NewOptions(app.baseOpts...), "delivery", 1, 0)

	release := make(chan struct{})
	pool.Submit(func(context.Context) { <-release })
	app.flusher.dirty.Store(false)
	close(release)

	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}

	if !app.flusher.dirty.Load() {
		t.Error("no save is due after a background job")
	}
}

// TestFailedSeedMakesSaveDue: a seed that fails half way keeps what it made, so
// a save is due.
func TestFailedSeedMakesSaveDue(t *testing.T) {
	app := newTestApp(t, *persistConfig(filepath.Join(t.TempDir(), "state.json")))
	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	t.Cleanup(srv.Close)

	app.flusher.dirty.Store(false)

	if code, body := postAdmin(t, srv, "seed", []byte(`{"buckets":[{"name":"one"},{"name":"one"}]}`)); code != http.StatusBadRequest {
		t.Fatalf("seed = %d %s, want 400", code, body)
	}

	if got := bucketNames(t, app); got != "one" {
		t.Fatalf("buckets = %q, want one", got)
	}

	if !app.flusher.dirty.Load() {
		t.Error("no save is due after a seed that failed half way")
	}
}
