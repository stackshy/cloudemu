package serverkit

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/atomicfile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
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
func (a *App) takeCapture(ctx context.Context, includeBodies bool) (*persist.Frozen, error) {
	a.exportMu.RLock()
	defer a.exportMu.RUnlock()

	if s := a.stuck.Load(); s != nil {
		select {
		case <-s.Done:
		case <-a.clock.After(captureDrain):
		case <-ctx.Done():
		}
	}

	resume, err := a.gate.Pause(ctx, captureDrain)
	if err != nil {
		return nil, err
	}
	defer resume()

	// Only one freeze that was given up may be running.
	if s := a.stuck.Load(); s != nil {
		select {
		case <-s.Done:
			a.stuck.Store(nil)
		default:
			return nil, s
		}
	}

	// Read during the pause: a request may have made a new AWS region just
	// before it.
	a.rebuildMu.Lock()
	targets, err := a.persistTargets()
	a.rebuildMu.Unlock()

	if err != nil {
		return nil, err
	}

	frozen, err := persist.Freeze(ctx, targets, persist.Options{IncludeBodies: includeBodies}, a.clock, freezeLimit)

	if stuck := persist.Stuck(err); stuck != nil {
		a.stuck.Store(stuck)
	}

	return frozen, err
}

// skipped reports an error of takeCapture that only means "not now".
func skipped(err error) bool {
	return snapshot.IsBusy(err) || persist.Stuck(err) != nil
}

// saveState writes the state of every target to the state file.
func (a *App) saveState(ctx context.Context, includeBodies bool) error {
	frozen, err := a.takeCapture(ctx, includeBodies)
	if err != nil {
		return err
	}

	return atomicfile.Write(a.cfg.StateFile, func(w io.Writer) error { return frozen.WriteBundle(ctx, w) })
}

// snapshot takes a snapshot of current state for GET /_cloudemu/snapshot. It
// acts on the whole emulator, like reset, so a call to any provider port covers
// every provider. A name puts a meta section in the bundle.
func (a *App) snapshot(ctx context.Context, name string) (write func(io.Writer) error, err error) {
	frozen, err := a.takeCapture(ctx, true)
	if err != nil {
		return nil, err
	}

	if name != "" {
		frozen.Meta = &persist.Meta{
			Name: name, CreatedAt: a.clock.Now().UTC().Format(time.RFC3339), CloudemuVersion: a.cfg.Version,
		}
	}

	return func(w io.Writer) error {
		err := frozen.WriteBundle(ctx, w)
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(a.out, "warning: snapshot export: %v\n", err)
		}

		return err
	}, nil
}

// checkpoint takes a time-travel snapshot.
func (a *App) checkpoint() (*persist.Capture, error) {
	frozen, err := a.takeCapture(context.Background(), true)
	if err != nil {
		return nil, err
	}

	return frozen.Capture(context.Background())
}
