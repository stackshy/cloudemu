package serverkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// The snapshot key of the shared Kubernetes data plane and of its one service.
const (
	kubernetesKey = "kubernetes"
	dataPlaneKey  = "dataplane"
)

// errNotRunning means a bundle holds resources of a provider serve does not
// run. Loading the rest would lose them without a word.
var errNotRunning = errors.New("not running, and the snapshot holds state for it")

// freshShapes holds the persist.Shape of every service of a freshly built
// provider by snapshot key. Shapes never change in one process, so each
// provider is built once, on first need.
type freshShapes struct {
	mu    sync.Mutex
	byKey map[string]map[string]string
}

// stoppedFailures returns one failure per section of dropped that is not
// empty: a service of it has another shape than in a fresh provider.
func (a *App) stoppedFailures(ctx context.Context, dropped map[string]persist.ProviderState) []error {
	var failures []error

	for _, key := range slices.Sorted(maps.Keys(dropped)) {
		fresh, err := a.freshShape(ctx, key)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", key, err))

			continue
		}

		var held []string

		for _, svc := range slices.Sorted(maps.Keys(dropped[key].Services)) {
			if want, ok := fresh[svc]; !ok || persist.Shape(dropped[key].Services[svc]) != want {
				held = append(held, svc)
			}
		}

		if len(held) > 0 {
			failures = append(failures, fmt.Errorf("%s: %w: %s", key, errNotRunning, strings.Join(held, ", ")))
		}
	}

	return failures
}

// freshShape returns the shapes of the services a fresh provider saves under
// the snapshot key.
func (a *App) freshShape(ctx context.Context, key string) (map[string]string, error) {
	a.shapes.mu.Lock()
	defer a.shapes.mu.Unlock()

	if shapes, ok := a.shapes.byKey[key]; ok {
		return shapes, nil
	}

	services, err := a.freshServices(ctx, key)
	if err != nil {
		return nil, err
	}

	shapes := make(map[string]string, len(services))
	for name, state := range services {
		shapes[name] = persist.Shape(state)
	}

	if a.shapes.byKey == nil {
		a.shapes.byKey = map[string]map[string]string{}
	}

	a.shapes.byKey[key] = shapes

	return shapes, nil
}

// freshServices exports a provider built for it, without engines.
func (a *App) freshServices(ctx context.Context, key string) (map[string]json.RawMessage, error) {
	if key == kubernetesKey {
		ps, err := persist.Export(ctx, persist.Services{dataPlaneKey: kubernetes.NewAPIServer()}, persist.Options{})

		return ps.Services, err
	}

	set, err := a.buildSet([]string{sectionOf(key)}, nil, &Engines{})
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

	ps, err := persist.Export(ctx, services, persist.Options{})

	return ps.Services, err
}
