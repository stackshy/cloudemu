package cloudrun

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// execution ran to completion, so nothing runs again and its handles are gone.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatal(err)
	}

	if _, err := from.RunJob(ctx, "batch"); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again)

	if n := to.engineHandles.Len(); n != 0 {
		t.Errorf("%d jobs keep container handles of the old engine, want 0", n)
	}
}
