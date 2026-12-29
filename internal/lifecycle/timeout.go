package lifecycle

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// CallWithTimeout runs fn, giving up with timedOut=true when d (0 = none)
// elapses first. The abandoned call keeps running until it sees its context
// end, but its result is dropped, so fn must not touch the caller's state. A
// panic in fn is raised again here, on the caller's goroutine.
//
// With a timeout fn runs in a write scope of its own, because it may outlive
// the caller's, and the caller's is parked meanwhile: the caller holds no lock.
func CallWithTimeout[T any](ctx context.Context, d time.Duration, fn func(context.Context) T) (res T, timedOut bool) {
	if d <= 0 {
		return fn(ctx), false
	}

	cctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()

	type outcome struct {
		res      T
		panicked any
	}

	ch := make(chan outcome, 1)

	resume := snapshot.Park(ctx)
	defer resume()

	go func() {
		fctx, exit := snapshot.Detach(cctx)
		defer exit()

		var o outcome

		defer func() {
			o.panicked = recover()
			ch <- o
		}()

		o.res = fn(fctx)
	}()

	select {
	case o := <-ch:
		if o.panicked != nil {
			panic(o.panicked)
		}

		return o.res, false
	case <-cctx.Done():
		return res, ctx.Err() == nil
	}
}
