package serverkit

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/persist"
)

// openState opens the state directory of --state-file. It fails when another
// server uses it and when it cannot be read: starting empty would save over the
// state of the user.
func (a *App) openState() (*persist.StateDir, error) {
	state, err := persist.OpenStateDir(a.cfg.StateFile)
	if err != nil {
		return nil, a.stateError(err)
	}

	for _, w := range state.Warnings() {
		fmt.Fprintf(a.out, "warning: state file %s: %s\n", a.cfg.StateFile, w)
	}

	return state, nil
}

// fillFromStateDir loads the saved state into set, the first provider set.
// Without any saved state the server starts empty, as it does without
// --persist. What belongs to providers that do not run stays on disk.
func (a *App) fillFromStateDir(ctx context.Context, set *providerSet) error {
	targets, err := set.persistTargets()
	if err != nil {
		return err
	}

	off := func(key, service string) bool { return stopped(set.running, key, service) }

	if err := a.state.Restore(ctx, targets, set.awsRegionEnsure(), off); err != nil {
		return a.stateError(err)
	}

	return nil
}

func (a *App) stateError(err error) error {
	return fmt.Errorf("restore persisted state: state file %s: %w; nothing was changed: move or delete it and %[1]s.d to start empty",
		a.cfg.StateFile, err)
}

// saveState writes what changed since the last save to the state directory.
func (a *App) saveState(ctx context.Context, includeBodies bool) error {
	frozen, err := a.takeCapture(ctx, persist.Options{
		IncludeBodies: includeBodies, Saved: a.state.Saved, Unchanged: a.state.Unchanged,
	})
	if err != nil {
		return err
	}

	frozen.Meta = a.captureMeta("")

	// ctx limits the wait for the capture. A write that began is not cut off:
	// on a stop there is no later save.
	_, err = a.state.Save(context.WithoutCancel(ctx), frozen)

	return err
}

func (a *App) captureMeta(name string) *persist.Meta {
	return &persist.Meta{Name: name, CreatedAt: a.clock.Now().UTC().Format(time.RFC3339), CloudemuVersion: a.cfg.Version}
}

// stopped reports whether the snapshot section key belongs to a provider that
// serve knows and that is not in running, the Kubernetes data plane included. A
// key of no known provider is not stopped, so a restore fails on it. The
// clusters advertise their CA also when the data plane is off.
func stopped(running []*Backend, key, service string) bool {
	p := sectionOf(key)
	if !slices.Contains([]string{providerAWS, providerAzure, providerGCP, providerOCI, backendK8s}, p) {
		return false
	}

	if p == backendK8s && service == clusterCAService {
		return false
	}

	return !slices.ContainsFunc(running, func(b *Backend) bool { return b.Name == p })
}
