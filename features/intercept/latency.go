package intercept

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

type delayedKey struct{}

// Delay waits d on clock and returns ctx marked as delayed, so a driver call
// made with it does not wait again. The caller's write scope is parked for the
// wait: it writes nothing, so it must not hold up a snapshot. When ctx ends
// first, Delay returns at once with ctx.Err(); the returned ctx is marked then
// too.
func Delay(ctx context.Context, clock config.Clock, d time.Duration) (context.Context, error) {
	resume := snapshot.Park(ctx)
	defer resume()

	marked := context.WithValue(ctx, delayedKey{}, true)

	select {
	case <-clock.After(d):
		return marked, nil
	case <-ctx.Done():
		return marked, ctx.Err()
	}
}

// Delayed reports whether the request ctx belongs to has had its delay.
func Delayed(ctx context.Context) bool {
	marked, _ := ctx.Value(delayedKey{}).(bool)

	return marked
}
