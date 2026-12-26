package serverkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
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

	fresh, err := a.buildSet(a.sel, a.newDataPlane(a.k8sBackend != nil), &a.engines)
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
	// Each cloud registers how it verifies the Kubernetes tokens it issues.
	k8sVerifiers := &kubeserver.Verifiers{}

	for _, p := range sel {
		b, err := a.buildProvider(p, set, k8sVerifiers, opts)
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

	if k8s := set.k8s; k8s != nil {
		set.running = append(set.running, a.k8sBackendFor(k8s, a.k8sHandler(k8s, k8sVerifiers)))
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

// restoreInto loads snap into set, a freshly built one, and reports every
// failure in one *persist.RestoreError. AWS regions of snap that set does not
// have yet are created.
func (s *providerSet) restoreInto(ctx context.Context, snap *persist.Snapshot) error {
	targets, err := s.persistTargets()
	if err != nil {
		return err
	}

	return persist.Apply(ctx, snap, targets, s.awsRegionEnsure())
}

// sectionOf returns the provider a snapshot key belongs to: "aws" for "aws"
// and "aws@<region>".
func sectionOf(key string) string {
	p, _, _ := strings.Cut(key, "@")

	return p
}

// dropStopped removes the sections of snap that belong to providers serve
// knows but does not run, the Kubernetes data plane included, and returns the
// removed ones by key. A key of no known provider stays, so the restore fails
// on it.
func (a *App) dropStopped(snap *persist.Snapshot) (dropped map[string]persist.ProviderState) {
	dropped = map[string]persist.ProviderState{}

	known := []string{providerAWS, providerAzure, providerGCP, providerOCI, backendK8s}

	running := slices.Clone(a.sel)
	if a.k8sBackend != nil {
		running = append(running, backendK8s)
	}

	for key, ps := range maps.Clone(snap.Providers) {
		if p := sectionOf(key); slices.Contains(known, p) && !slices.Contains(running, p) {
			dropped[key] = ps

			delete(snap.Providers, key)
		}
	}

	keepClusterCA(snap, dropped)

	return dropped
}

// keepClusterCA puts the CA of a dropped Kubernetes section back into snap:
// the clusters advertise it also when the data plane is off.
func keepClusterCA(snap *persist.Snapshot, dropped map[string]persist.ProviderState) {
	ps, ok := dropped[backendK8s]
	if !ok {
		return
	}

	ca, ok := ps.Services[clusterCAService]
	if !ok {
		return
	}

	rest := maps.Clone(ps.Services)
	delete(rest, clusterCAService)

	kept := ps
	kept.Services = map[string]json.RawMessage{clusterCAService: ca}
	snap.Providers[backendK8s] = kept

	ps.Services = rest
	dropped[backendK8s] = ps
}

// restoreFailures returns what persist.Apply reported, one error per part.
func restoreFailures(err error) []error {
	var failed *persist.RestoreError
	if errors.As(err, &failed) {
		return failed.Failures
	}

	if err != nil {
		return []error{err}
	}

	return nil
}
