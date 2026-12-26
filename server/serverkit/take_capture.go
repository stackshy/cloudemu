package serverkit

import (
	"context"
	"encoding/json"
	"errors"
	"time"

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

	frozen, err := persist.Freeze(ctx, targets, persist.Options{IncludeAssets: includeBodies}, a.clock, freezeLimit)

	var stuck *persist.StuckError
	if errors.As(err, &stuck) {
		a.stuck.Store(stuck)
	}

	return frozen, err
}

// skipped reports an error of takeCapture that only means "not now".
func skipped(err error) bool {
	var (
		busy  *snapshot.BusyError
		stuck *persist.StuckError
	)

	return errors.As(err, &busy) || errors.As(err, &stuck)
}

// saveState writes the state of every target to the state file.
func (a *App) saveState(ctx context.Context, includeBodies bool) error {
	snap, err := a.capture(ctx, includeBodies)
	if err != nil {
		return err
	}

	return snap.WriteFile(a.cfg.StateFile)
}

// snapshot captures current state as JSON. It acts on the whole emulator, like
// reset, so a call to any provider port covers every provider.
func (a *App) snapshot() ([]byte, error) {
	snap, err := a.capture(context.Background(), true)
	if err != nil {
		return nil, err
	}

	return json.MarshalIndent(snap, "", "  ")
}

func (a *App) capture(ctx context.Context, includeBodies bool) (persist.Snapshot, error) {
	frozen, err := a.takeCapture(ctx, includeBodies)
	if err != nil {
		return persist.Snapshot{}, err
	}

	return frozen.Encode(ctx)
}
