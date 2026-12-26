package serverkit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/persist"
)

// errNotRunning means a bundle holds resources of a provider serve does not
// run. Loading the rest would lose them without a word.
var errNotRunning = errors.New("not running, and the snapshot holds state for it")

// stoppedFailures returns one failure per section of dropped that is not
// empty: a service of it has another shape than in a fresh provider.
func (a *App) stoppedFailures(ctx context.Context, dropped map[string]persist.Segments) []error {
	var failures []error

	for _, key := range slices.Sorted(maps.Keys(dropped)) {
		fresh, err := a.freshShape(ctx, key)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", key, err))

			continue
		}

		var held []string

		for _, svc := range slices.Sorted(maps.Keys(dropped[key])) {
			if want, ok := fresh[svc]; !ok || persist.Shape(dropped[key][svc]) != want {
				held = append(held, svc)
			}
		}

		if len(held) > 0 {
			failures = append(failures, fmt.Errorf("%s: %w: %s", key, errNotRunning, strings.Join(held, ", ")))
		}
	}

	return failures
}

// freshShape returns the persist.Shape of each service a freshly built provider
// saves under the snapshot key.
func (a *App) freshShape(ctx context.Context, key string) (map[string]string, error) {
	services, err := a.freshServices(ctx, key)
	if err != nil {
		return nil, err
	}

	shapes := make(map[string]string, len(services))
	for name, state := range services {
		shapes[name] = persist.Shape(state)
	}

	return shapes, nil
}

// freshServices exports a provider built for it, without engines.
func (a *App) freshServices(ctx context.Context, key string) (persist.Segments, error) {
	var sel []string
	if key != backendK8s {
		sel = []string{sectionOf(key)}
	}

	set, err := a.buildSet(sel, a.newDataPlane(key == backendK8s), &Engines{})
	defer a.discardSet(set)

	if err != nil {
		return nil, err
	}

	targets, err := set.persistTargets()
	if err != nil {
		return nil, err
	}

	services, ok := targets[key]
	if ensure := set.awsRegionEnsure(); !ok && ensure != nil {
		if services, _, err = ensure(key); err != nil {
			return nil, err
		}
	}

	frozen, err := persist.Freeze(ctx, map[string]persist.Services{key: services}, persist.Options{}, a.clock, 0)
	if err != nil {
		return nil, err
	}

	fresh, err := frozen.Capture(ctx)
	if err != nil {
		return nil, err
	}

	return fresh.Providers[key], nil
}
