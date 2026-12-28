package serverkit

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

const (
	// captureDrain is how long a save or an export waits for running requests,
	// calls and ticks to end or park before it gives up.
	captureDrain = time.Second
	// freezeLimit is how long the services may take to hand over their state.
	// They only copy references, so one that needs longer is broken.
	freezeLimit = 2 * time.Second
)

// takeCapture freezes the state of every provider and of the Kubernetes data
// plane at one instant. It is the only way state leaves the App: the flusher,
// GET /_cloudemu/snapshot and a time-travel save all use it. The writers are
// paused only while the services hand over their state, and go on while the
// caller encodes it. When they do not come to rest, or a service does not
// answer, the error is a *snapshot.BusyError or a *persist.StuckError and there
// is no capture: one of a half-done write is never made.
//
// The storage engine keeps the bytes the capture names until release is called.
func (a *App) takeCapture(ctx context.Context, o persist.Options) (f *persist.Frozen, release func(context.Context), err error) {
	a.exportMu.RLock()
	defer a.exportMu.RUnlock()

	a.awaitStuck(ctx)

	resume, err := a.gate.Pause(ctx, captureDrain)
	if err != nil {
		return nil, nil, err
	}
	defer resume()

	// Only one freeze that was given up may be running.
	if s := a.stuck.Load(); s != nil {
		select {
		case <-s.Done:
			a.stuck.Store(nil)
		default:
			return nil, nil, s
		}
	}

	// Read during the pause: a request may have made a new AWS region just
	// before it.
	a.rebuildMu.Lock()
	targets, err := a.persistTargets()
	a.rebuildMu.Unlock()

	if err != nil {
		return nil, nil, err
	}

	release = a.holdStorage()

	f, err = persist.Freeze(ctx, targets, o, a.clock, freezeLimit)
	if stuck := persist.Stuck(err); stuck != nil {
		a.stuck.Store(stuck)
	}

	if err != nil {
		release(ctx)

		return nil, nil, err
	}

	return f, release, nil
}

// awaitStuck gives a freeze that was given up a while to end.
func (a *App) awaitStuck(ctx context.Context) {
	s := a.stuck.Load()
	if s == nil {
		return
	}

	select {
	case <-s.Done:
	case <-a.clock.After(captureDrain):
	case <-ctx.Done():
	}
}

// holdStorage keeps the bytes in the storage engine that the state names now,
// until the returned function is called.
func (a *App) holdStorage() (release func(context.Context)) {
	if a.reaper == nil {
		return func(context.Context) {}
	}

	return a.reaper.Hold()
}

// loadStored reads the bytes a bundle takes along out of the storage engine.
func (a *App) loadStored(ctx context.Context, ref memstore.StoredRef) ([]byte, error) {
	return storageengine.Load(ctx, a.engines.Storage, memstore.StoredBody(ref, 0))
}

// skipped reports an error of takeCapture that only means "not now".
func skipped(err error) bool {
	return snapshot.IsBusy(err) || persist.Stuck(err) != nil
}

// snapshot takes a snapshot of current state for GET /_cloudemu/snapshot. It
// acts on the whole emulator, like reset, so a call to any provider port covers
// every provider. A name puts a meta section in the bundle.
func (a *App) snapshot(ctx context.Context, name string) (write func(io.Writer) error, err error) {
	frozen, release, err := a.takeCapture(ctx, persist.Options{IncludeBodies: true, LoadStored: a.loadStored})
	if err != nil {
		return nil, err
	}

	if name != "" {
		frozen.Meta = a.captureMeta(name)
	}

	return func(w io.Writer) error {
		defer release(context.WithoutCancel(ctx))

		err := frozen.WriteBundle(ctx, w)
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(a.out, "warning: snapshot export: %v\n", err)
		}

		return err
	}, nil
}

// checkpoint takes a time-travel snapshot.
func (a *App) checkpoint() (*persist.Capture, error) {
	ctx := context.Background()

	frozen, release, err := a.takeCapture(ctx, persist.Options{IncludeBodies: true})
	if err != nil {
		return nil, err
	}

	state, err := frozen.Capture(ctx)
	if err != nil {
		release(ctx)

		return nil, err
	}

	state.Release = release

	return state, nil
}
