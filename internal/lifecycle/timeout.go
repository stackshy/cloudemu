package lifecycle

import (
	"context"
	"time"
)

// CallWithTimeout runs fn, giving up with timedOut=true when d (0 = none)
// elapses first. The abandoned call keeps running until it sees its context
// end, but its result is dropped, so fn must not touch the caller's state. A
// panic in fn is raised again here, on the caller's goroutine.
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

	go func() {
		var o outcome

		defer func() {
			o.panicked = recover()
			ch <- o
		}()

		o.res = fn(cctx)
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
