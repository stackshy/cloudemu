package serverkit

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// clusterCAService is the snapshot name of kubernetes.Targets.PKI.
const clusterCAService = "pki"

// installDrain is how long an install waits for running requests, calls and
// ticks to end or park before it gives up and changes nothing.
const installDrain = 5 * time.Second

// install is the one way a provider set becomes the current one: boot, reset,
// admin restore, `cloudemu snapshot load` and rewind all use it. It builds a
// fresh set off to the side, loads state into it with fill (nil for an empty
// set) and swaps it in. Until the swap the running set serves and nothing
// changes, so a build error, a fill error and a *snapshot.BusyError leave
// everything as it was. warnings lists what went wrong after the swap.
func (a *App) install(fill func(context.Context, *providerSet) error) (warnings []string, err error) {
	a.installMu.Lock()
	defer a.installMu.Unlock()

	ctx := context.Background()

	engines := a.engines
	if a.reaper != nil {
		engines.Storage = a.reaper
	}

	fresh, err := a.buildSet(a.sel, a.newDataPlane(a.k8sBackend != nil), &engines)
	if err == nil && fill != nil {
		err = fill(ctx, fresh)
	}

	if err != nil {
		a.discardSet(fresh)

		return nil, err
	}

	return a.installSet(ctx, fresh, fill != nil)
}

// installSet pauses the writers, makes fresh the current set and retires the
// one it replaces. The writers stay paused until the old set is closed, the
// engines are empty and, when fresh was filled, its resources are back in them,
// so nothing the fresh set makes is lost, but not longer than the shutdown
// timeout. An export in progress ends first, and none starts before the install
// is done.
func (a *App) installSet(ctx context.Context, fresh *providerSet, filled bool) (warnings []string, err error) {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()

	resume, err := a.gate.Pause(ctx, installDrain)
	if err != nil {
		a.discardSet(fresh)

		return nil, err
	}
	defer resume()

	old := a.swap(fresh)
	// Every scope that is left is parked and writes to the old set.
	a.gate.Retire()

	ctx, cancel := context.WithTimeout(ctx, a.shutdownTimeout())
	defer cancel()

	warnings = a.retireSet(ctx, old)
	// The old set is closed, so none of its deletes can come after this.
	if a.reaper != nil {
		a.reaper.Restored(fresh.stored)
	}

	if filled {
		warnings = append(warnings, reconcileSet(ctx, fresh)...)
	}

	for _, w := range warnings {
		a.installWarnings++
		fmt.Fprintf(a.out, "warning: install: %s (%d since start)\n", w, a.installWarnings)
	}

	return warnings, nil
}

// buildSet builds the providers sel around the data plane and CA of kube, with
// their own view of engines. On an error it returns the set too, for discardSet.
func (a *App) buildSet(sel []string, kube kubernetes.Targets, engines *Engines) (*providerSet, error) {
	set := &providerSet{
		k8s:         kube.DataPlane,
		pki:         kube.PKI,
		snapTargets: make(map[string]persist.Services, len(sel)),
		engineSet:   newEngineSet(engines),
	}

	opts := append(slices.Clone(a.baseOpts), set.engineSet.options()...)
	opts = append(opts, config.WithClusterCA(set.pki))
	k8s := a.newKubeFront(set.k8s)

	for _, p := range sel {
		b, err := a.buildProvider(p, set, k8s, opts)
		// Kept on an error too, so the caller closes what was built.
		b.backend.Name = p
		set.running = append(set.running, &b.backend)

		if err != nil {
			return set, fmt.Errorf("build %s provider: %w", p, err)
		}

		// AWS state is per region, captured under "aws"/"aws@<region>" keys from
		// the mux at snapshot time, never as a single "aws" entry here.
		if b.snap != nil {
			set.snapTargets[p] = b.snap
		}

		if b.mux != nil {
			set.awsMux = b.mux
		}
	}

	if k8s.api != nil {
		set.running = append(set.running, a.k8sBackendFor(k8s))
	}

	return set, nil
}

// swap makes fresh the current set and returns the one it replaces.
func (a *App) swap(fresh *providerSet) *providerSet {
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for _, p := range a.sel {
		a.current[p].Swap(fresh.backend(p).Handler)
	}

	if a.k8sCurrent != nil {
		a.k8sCurrent.Swap(fresh.backend(backendK8s).Handler)
	}

	old := a.providerSet
	a.providerSet = fresh

	return old
}

// retireSet closes the replaced set, waits for its background work and its
// engine calls, and empties the engines, until ctx ends. It returns one warning
// per step that failed or still runs then. Engines whose calls still run are not
// emptied: that would drop what the fresh set makes.
// Boot replaces a set with no engine view, and leaves the engines alone.
func (a *App) retireSet(ctx context.Context, old *providerSet) (warnings []string) {
	if old.engineSet == nil {
		return nil
	}

	steps := make([]installStep, 0, len(old.running))

	for _, b := range old.running {
		if b.Closer != nil {
			steps = append(steps, startStep("closing the replaced "+b.Name+" provider", b.Closer.Close))
		}
	}

	if err := old.engineSet.close(ctx); err != nil {
		warnings = append(warnings, fmt.Sprintf("the engines were not emptied: %v", err))
	} else {
		for _, e := range a.engines.resettable() {
			if r, ok := e.(config.EngineResetter); ok {
				steps = append(steps, startStep(fmt.Sprintf("emptying engine %T", e), func() error { return r.ResetEngine(ctx) }))
			}
		}
	}

	return append(warnings, waitSteps(ctx, steps)...)
}

// reconcileSet has every service of set back its engine resources again. It
// returns one warning per service that failed or still runs when ctx ends. A
// service that still runs then goes on in the background: each of its engine
// calls ends in a commit that checks the resource is still there.
func reconcileSet(ctx context.Context, set *providerSet) (warnings []string) {
	targets, err := set.persistTargets()
	if err != nil {
		return []string{fmt.Sprintf("the engine resources were not started: %v", err)}
	}

	work := context.WithoutCancel(ctx)

	var steps []installStep

	for _, p := range slices.Sorted(maps.Keys(targets)) {
		for _, name := range slices.Sorted(maps.Keys(targets[p])) {
			if r, ok := targets[p][name].(config.EngineReconciler); ok {
				steps = append(steps, startStep("starting the engine resources of "+p+"/"+name,
					func() error { return r.ReconcileEngines(work) }))
			}
		}
	}

	return waitSteps(ctx, steps)
}

// waitSteps waits for steps and returns their warnings.
func waitSteps(ctx context.Context, steps []installStep) (warnings []string) {
	for _, wait := range steps {
		if w := wait(ctx); w != "" {
			warnings = append(warnings, w)
		}
	}

	return warnings
}

// discardSet closes a set that never served. It leaves the engines alone: the
// running set uses them.
func (a *App) discardSet(set *providerSet) {
	ctx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout())
	defer cancel()

	_ = set.engineSet.close(ctx) // it made no engine call

	for _, b := range set.running {
		if b.Closer == nil {
			continue
		}

		if err := b.Closer.Close(); err != nil {
			fmt.Fprintf(a.out, "warning: closing the discarded %s provider: %v\n", b.Name, err)
		}
	}
}

// installStep waits for one step of an install until ctx ends and returns a
// warning when the step failed or still runs then.
type installStep func(ctx context.Context) (warning string)

// startStep runs fn on its own goroutine. Nobody waits for one that outlives
// the install, so fn must be safe to go on after it.
func startStep(name string, fn func() error) installStep {
	done := make(chan error, 1)

	lifecycle.NewGroup().Start(func(context.Context) { done <- fn() })

	return func(ctx context.Context) string {
		var err error

		select {
		case err = <-done:
		case <-ctx.Done():
			select {
			case err = <-done: // both were ready
			default:
				return name + ": still running after the shutdown timeout"
			}
		}

		if err != nil {
			return fmt.Sprintf("%s: %v", name, err)
		}

		return ""
	}
}

// restoreInto loads state into set, a freshly built one, and reports every
// failure in one *persist.RestoreError. AWS regions of state that set does not
// have yet are created.
func (s *providerSet) restoreInto(ctx context.Context, state *persist.Capture) error {
	targets, err := s.persistTargets()
	if err != nil {
		return err
	}

	s.stored = state.Stored

	if err := persist.Apply(ctx, state, targets, s.awsRegionEnsure()); err != nil {
		return err
	}

	return s.validate(ctx)
}

// validate asks every service of a set that was just loaded whether its state
// fits the others (snapshot.Validator), and returns every refusal in one
// *persist.RestoreError.
func (s *providerSet) validate(ctx context.Context) error {
	// Again: the load may have created AWS regions.
	targets, err := s.persistTargets()
	if err != nil {
		return err
	}

	var failures []error

	for _, p := range slices.Sorted(maps.Keys(targets)) {
		for _, name := range slices.Sorted(maps.Keys(targets[p])) {
			v, ok := targets[p][name].(snapshot.Validator)
			if !ok {
				continue
			}

			if err := v.ValidateRestored(ctx); err != nil {
				failures = append(failures, fmt.Errorf("%s/%s: %w", p, name, err))
			}
		}
	}

	if len(failures) > 0 {
		return &persist.RestoreError{Failures: failures}
	}

	return nil
}

// sectionOf returns the provider a snapshot key belongs to: "aws" for "aws"
// and "aws@<region>".
func sectionOf(key string) string {
	p, _, _ := strings.Cut(key, "@")

	return p
}

// dropStopped splits off what state holds for providers that are not in
// running. state is not changed: time travel may restore it again.
func dropStopped(running []*Backend, state *persist.Capture) (kept *persist.Capture, dropped map[string]persist.Segments) {
	rest := *state
	rest.Providers = make(map[string]persist.Segments, len(state.Providers))
	dropped = map[string]persist.Segments{}

	for key, services := range state.Providers {
		if len(services) == 0 && !stopped(running, key, "") {
			rest.Providers[key] = services
		}

		for name, segment := range services {
			into := rest.Providers
			if stopped(running, key, name) {
				into = dropped
			}

			if into[key] == nil {
				into[key] = persist.Segments{}
			}

			into[key][name] = segment
		}
	}

	return &rest, dropped
}

// restoreFailures returns what persist.Apply reported, one error per part.
func restoreFailures(err error) []error {
	if failed := persist.Failures(err); failed != nil {
		return failed
	}

	if err != nil {
		return []error{err}
	}

	return nil
}
