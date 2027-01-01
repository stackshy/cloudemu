package serverkit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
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

	a.releaseSaved = a.holdStorage()

	return nil
}

func (a *App) stateError(err error) error {
	file := a.cfg.StateFile

	return fmt.Errorf("restore persisted state: state file %s: %w; nothing was changed%s", file, err, stateHint(file, err))
}

// stateHint says what helps when serve cannot use the state file. Starting empty
// is for a state this build cannot read. It must not cost the state of a server
// that runs, or one that only this user cannot reach.
func stateHint(file string, err error) string {
	data := persist.StateDataDir(file)

	var errno syscall.Errno

	switch {
	case errors.Is(err, persist.ErrStateInUse):
		return ": stop the other server or use another --state-file"
	case errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf(": %s must be able to write to the directory %s and what is in it; "+
			"in Docker mount a named volume there or run the container with --user \"$(id -u):$(id -g)\"", processUser(), filepath.Dir(data))
	case errors.Is(err, syscall.EROFS):
		return fmt.Sprintf(": the directory %s must be on a file system that is not read-only", filepath.Dir(data))
	case errors.Is(err, persist.ErrStateMounted), errors.As(err, &errno) && !errors.Is(err, fs.ErrNotExist):
		return ""
	default:
		return fmt.Sprintf(": move or delete it and %s to start empty", data)
	}
}

func processUser() string {
	if uid := os.Getuid(); uid >= 0 {
		return fmt.Sprintf("the user of serve (uid %d)", uid)
	}

	return "the user of serve"
}

// saveState writes what changed since the last save to the state directory.
func (a *App) saveState(ctx context.Context, includeBodies bool) error {
	frozen, release, err := a.takeCapture(ctx, persist.Options{
		IncludeBodies: includeBodies, Saved: a.state.Saved, Unchanged: a.state.Unchanged,
	})
	if err != nil {
		return err
	}

	frozen.Meta = a.captureMeta("")

	// ctx limits the wait for the capture. A write that began is not cut off:
	// on a stop there is no later save.
	_, err = a.state.Save(context.WithoutCancel(ctx), frozen)
	if err == nil {
		// What the state directory names now replaces what it named before.
		release, a.releaseSaved = a.releaseSaved, release
	}

	release(context.WithoutCancel(ctx))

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
