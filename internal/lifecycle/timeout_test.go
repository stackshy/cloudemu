package lifecycle

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// TestAbandonedCallKeepsItsScope: a call that outlives its timeout still
// counts as a writer after the scope of its caller ended.
func TestAbandonedCallKeepsItsScope(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	ctx, exit := gate.EnterContext(t.Context(), "caller")
	release, done := make(chan struct{}), make(chan struct{})

	_, timedOut := CallWithTimeout(ctx, time.Millisecond, func(context.Context) int {
		defer close(done)

		<-release

		return 0
	})
	if !timedOut {
		t.Fatal("the call did not time out")
	}

	exit()

	if w := gate.Writers(); len(w) != 1 || w[0].Label != "caller" {
		t.Fatalf("writers after the timeout = %+v, want the abandoned call", w)
	}

	close(release)
	<-done
	waitFor(t, "the scope to end", func() bool { return len(gate.Writers()) == 0 })
}
