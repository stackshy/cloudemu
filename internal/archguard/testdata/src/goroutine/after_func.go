package goroutine

import (
	"context"
	"io"
	"sync"
	"time"
)

func afterFunc(ctx context.Context, work func()) {
	context.AfterFunc(ctx, work)              // want
	context.AfterFunc(ctx, func() { work() }) // want
}

// What only ends or wakes the caller's own work is no background work.
func streamEnd(ctx context.Context, idle *sync.Cond, body io.Closer, setDeadline func(time.Time)) {
	run, cancel := context.WithCancel(ctx)
	defer cancel()

	context.AfterFunc(ctx, cancel)
	context.AfterFunc(run, func() { _ = body.Close() })
	context.AfterFunc(run, func() { setDeadline(time.Now().Add(time.Second)) })
	context.AfterFunc(run, func() {
		idle.L.Lock()
		defer idle.L.Unlock()

		idle.Broadcast()
	})
}
