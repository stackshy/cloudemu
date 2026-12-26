package persist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Frozen is the state of every provider at the moment of a Freeze. Writers may
// go on while it is encoded.
type Frozen struct {
	providers map[string]map[string]snapshot.Frozen
	// idCounter is the shared id counter (internal/idgen) read after the
	// services were frozen, so it is at least the suffix of every id in them.
	idCounter uint64
}

// StuckError means a service's Snapshot did not return in time, which is a bug
// of the service: Snapshot only copies references.
type StuckError struct {
	Service string          // provider/service
	Limit   time.Duration   // how long Freeze waited
	Done    <-chan struct{} // closed when the freeze that was given up returns
}

func (e *StuckError) Error() string {
	return fmt.Sprintf("%s did not freeze its state within %s", e.Service, e.Limit)
}

// Stuck returns the *StuckError err holds, or nil.
func Stuck(err error) *StuckError {
	var stuck *StuckError
	if errors.As(err, &stuck) {
		return stuck
	}

	return nil
}

// Freeze takes the state of every provider in targets, in the order of their
// names. For one instant across them the caller holds the writers for the time
// of the call. Freeze gives up after limit on clock with a *StuckError. A limit
// of 0 is none, and so is any on a clock that stands still, such as
// config.FakeClock.
func Freeze(ctx context.Context, targets map[string]Services, opts Options, clock snapshot.Clock, limit time.Duration) (*Frozen, error) {
	if limit <= 0 {
		return freeze(ctx, targets, opts, nil)
	}

	var (
		at     atomic.Pointer[string]
		frozen *Frozen
		err    error
		done   = make(chan struct{})
		start  = clock.Now()
		expire = clock.After(limit)
	)

	first := "the first service"
	at.Store(&first)

	lifecycle.NewGroup().Start(func(context.Context) {
		defer close(done)

		frozen, err = freeze(ctx, targets, opts, &at)
	})

	select {
	case <-done:
		return frozen, err
	case <-expire:
	}

	if clock.Now().Sub(start) < limit {
		<-done
	}

	select {
	case <-done:
		return frozen, err
	default:
		return nil, &StuckError{Service: *at.Load(), Limit: limit, Done: done}
	}
}

// freeze is Freeze without a limit. It keeps the service it is at in at.
func freeze(ctx context.Context, targets map[string]Services, opts Options, at *atomic.Pointer[string]) (*Frozen, error) {
	f := &Frozen{providers: make(map[string]map[string]snapshot.Frozen, len(targets))}

	for _, provider := range sortedKeys(targets) {
		f.providers[provider] = map[string]snapshot.Frozen{}

		for _, name := range sortedKeys(targets[provider]) {
			s := targets[provider][name]
			if s == nil {
				continue
			}

			service := path.Join(provider, name)
			if at != nil {
				at.Store(&service)
			}

			state, err := s.Snapshot(ctx, snapshot.Options{IncludeBodies: opts.IncludeAssets})
			if err != nil {
				return nil, fmt.Errorf("snapshot %s: %w", service, err)
			}

			f.providers[provider][name] = state
		}
	}

	f.idCounter = idgen.Counter()

	return f, nil
}

// Encode returns f as a Snapshot. It can be called more than once.
func (f *Frozen) Encode(ctx context.Context) (Snapshot, error) {
	snap := Snapshot{
		Format: Format, FormatVersion: FormatVersion,
		Providers: make(map[string]ProviderState, len(f.providers)), Bodies: snapshot.BodyTable{},
	}

	for _, provider := range sortedKeys(f.providers) {
		ps := ProviderState{IDCounter: f.idCounter}

		for _, name := range sortedKeys(f.providers[provider]) {
			seg, err := snapshot.Encode(ctx, f.providers[provider][name], snap.Bodies)
			if err != nil {
				return Snapshot{}, fmt.Errorf("encode %s: %w", path.Join(provider, name), err)
			}

			if ps.Services == nil {
				ps.Services = map[string]json.RawMessage{}
			}

			ps.Services[name] = seg.State
		}

		snap.Providers[provider] = ps
	}

	return snap, nil
}
