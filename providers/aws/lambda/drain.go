package lambda

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/serverless/funcengine"
)

// maxDrains is how many removals wait for a running invocation at once. Later
// ones queue; one that finds the queue full is left to the function's next
// code update or delete.
const maxDrains = 64

// Draining removes engine deployments no function serves any more, once the
// invocations still running on them finish. An invocation can run for the
// function's whole timeout (up to 900 s), so nothing waits for it: the code
// update that retired the deployment returns and releases the function first, as
// real Lambda does.
//
// A key is marked in m.draining, under m.mu, in the critical section that stops
// the function from serving it, and stays marked until its removal finished.
// While it is marked CreateFunction does not deploy to it, so a late removal
// cannot take down a newer deployment, and a snapshot lists it as retired.

// beginDrain marks keys, which function name no longer serves, as draining and
// returns the ones the caller must pass to drainDeployments after it released
// m.mu. A key that is already draining is left to that drain. Callers hold m.mu.
func (m *Mock) beginDrain(name string, keys []string) []string {
	var started []string

	for _, key := range keys {
		if m.isDraining(key) {
			continue
		}

		started = append(started, key)
		m.draining[key] = name
	}

	return started
}

// isDraining reports whether the deployment under key is being removed. Callers
// hold m.mu.
func (m *Mock) isDraining(key string) bool {
	_, ok := m.draining[key]

	return ok
}

// drainingKeys lists the keys being removed for function name, sorted. Callers
// hold m.mu.
func (m *Mock) drainingKeys(name string) []string {
	var keys []string

	for key, owner := range m.draining {
		if owner == name {
			keys = append(keys, key)
		}
	}

	slices.Sort(keys)

	return keys
}

// drainDeployments removes the deployments beginDrain returned: at once when no
// invocation runs on them, otherwise in the background after the last one
// finishes. Callers hold neither m.mu nor need the engine reservation.
func (m *Mock) drainDeployments(ctx context.Context, keys []string) {
	for _, key := range keys {
		if !m.pins.busy(key) {
			m.removeDrained(ctx, key)

			continue
		}

		// The request that retired the deployment ends before the removal runs,
		// so the removal waits on the provider's drain pool, which Close ends.
		queued := m.drains.Submit(func(ctx context.Context) {
			if m.awaitIdle(ctx, key) && !m.keepRestored(key) {
				m.removeDrained(ctx, key)
			}
		})
		if !queued {
			m.endDrain(key, true)
		}
	}
}

// awaitIdle waits, with the job's write scope parked, until no invocation runs
// on key. It reports false when ctx ends first.
func (m *Mock) awaitIdle(ctx context.Context, key string) bool {
	unpark := snapshot.Park(ctx)
	defer unpark()

	return m.pins.wait(ctx, key)
}

// Close stops the removals still waiting for invocations to finish. The
// engine they would remove from is closed with the provider.
func (m *Mock) Close() error {
	return m.drains.Close()
}

// keepRestored ends the drain of key without a removal, and reports true, when
// a Restore that ran during the drain brought back a function that serves key.
func (m *Mock) keepRestored(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	fd, ok := m.funcs.Get(m.draining[key])
	if !ok || !fd.servesEngineKey(key) {
		return false
	}

	delete(m.draining, key)

	return true
}

// removeDrained removes the draining deployment under key and ends its drain. A
// failure has no caller to report to, so the key goes back to the function's
// retired list and the next code update or delete tries again.
func (m *Mock) removeDrained(ctx context.Context, key string) {
	err := m.removeRecovered(ctx, key)

	m.endDrain(key, err != nil)
}

// endDrain ends the drain of key. With retry set the deployment is still
// there, so the key goes back to the function's retired list.
func (m *Mock) endDrain(key string, retry bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := m.draining[key]
	delete(m.draining, key)

	if fd, ok := m.funcs.Get(name); ok && retry {
		fd.retired = retireEngineKey(fd.retired, key, fd.engineKey())
		m.funcs.Set(name, fd)
	}
}

// removeRecovered is funcengine.Remove with a panicking engine reported as an
// error: on a background goroutine the panic would end the process.
func (m *Mock) removeRecovered(ctx context.Context, key string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = cerrors.Newf(cerrors.Internal, "engine remove %s panicked: %v", key, r)
		}
	}()

	return funcengine.Remove(ctx, m.opts.FunctionEngine, key)
}
