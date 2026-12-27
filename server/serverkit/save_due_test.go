package serverkit

import (
	"context"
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
