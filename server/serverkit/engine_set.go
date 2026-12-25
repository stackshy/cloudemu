package serverkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Engines are the real data-plane engines of a serve process. The App owns
// them: every provider set it builds reaches them through its own view, a
// reset drops their data through config.EngineResetter, and the App closes
// each one that implements io.Closer once, after the final save. Nil fields
// keep that capability in memory.
type Engines struct {
	Database  config.DatabaseEngine
	Cache     config.CacheEngine
	Function  config.FunctionEngine
	Compute   config.ComputeEngine
	Container config.ContainerEngine
	Storage   config.StorageEngine
}

// anySet reports whether at least one engine is set.
func (e *Engines) anySet() bool {
	return e.Database != nil || e.Cache != nil || e.Function != nil ||
		e.Compute != nil || e.Container != nil || e.Storage != nil
}

// enginesFromOptions returns the engines set in o.
func enginesFromOptions(o *config.Options) Engines {
	return Engines{
		Database: o.DatabaseEngine, Cache: o.CacheEngine, Function: o.FunctionEngine,
		Compute: o.ComputeEngine, Container: o.ContainerEngine, Storage: o.StorageEngine,
	}
}

// resettable returns the raw engines a reset empties. Storage is left out:
// its bytes are what object records point at.
func (e *Engines) resettable() []any {
	return nonNil(e.Database, e.Cache, e.Function, e.Compute, e.Container)
}

// all returns every raw engine that is set.
func (e *Engines) all() []any {
	return nonNil(e.Database, e.Cache, e.Function, e.Compute, e.Container, e.Storage)
}

func nonNil(engines ...any) []any {
	out := engines[:0:0]

	for _, e := range engines {
		if e != nil {
			out = append(out, e)
		}
	}

	return out
}

// resetEngines calls ResetEngine on every engine a reset empties.
func (e *Engines) resetEngines(ctx context.Context) error {
	var errs []error

	for _, raw := range e.resettable() {
		if r, ok := raw.(config.EngineResetter); ok {
			if err := r.ResetEngine(ctx); err != nil {
				errs = append(errs, fmt.Errorf("reset %T: %w", raw, err))
			}
		}
	}

	return errors.Join(errs...)
}

// closeEngines closes every engine that implements io.Closer.
func (e *Engines) closeEngines() error {
	var errs []error

	for _, raw := range e.all() {
		if c, ok := raw.(io.Closer); ok {
			if err := c.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close %T: %w", raw, err))
			}
		}
	}

	return errors.Join(errs...)
}

// engineSet is the view of the engines one provider set uses. Each call parks
// the caller's write scope, since an engine call can take seconds, and counts
// as in flight. Once the set is closed, a call fails with Unavailable, so a
// provider set that was replaced can no longer reach the engines.
type engineSet struct {
	raw Engines

	mu       sync.Mutex
	closed   bool
	inflight int
	drained  chan struct{} // closed when the last call of a closed set returns
}

func newEngineSet(raw *Engines) *engineSet { return &engineSet{raw: *raw} }

// options returns the With<X>Engine options that give a provider set this
// view. A nil engine gets no option.
func (s *engineSet) options() []config.Option {
	var opts []config.Option

	if s.raw.Database != nil {
		opts = append(opts, config.WithDatabaseEngine(databaseView{s}))
	}

	if s.raw.Cache != nil {
		opts = append(opts, config.WithCacheEngine(cacheView{s}))
	}

	if s.raw.Function != nil {
		opts = append(opts, config.WithFunctionEngine(functionView{s}))
	}

	if s.raw.Compute != nil {
		opts = append(opts, config.WithComputeEngine(computeView{s}))
	}

	if s.raw.Container != nil {
		opts = append(opts, config.WithContainerEngine(containerView{s}))
	}

	if s.raw.Storage != nil {
		opts = append(opts, config.WithStorageEngine(storageView{s}))
	}

	return opts
}

// enter starts one engine call: it fails once the set is closed, and
// otherwise parks ctx's scope until the returned function ends the call.
func (s *engineSet) enter(ctx context.Context) (func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()

		return nil, cerrors.New(cerrors.Unavailable, "the engines of a replaced provider set are closed")
	}

	s.inflight++
	s.mu.Unlock()

	resume := snapshot.Park(ctx)

	return func() {
		resume()
		s.leave()
	}, nil
}

func (s *engineSet) leave() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.inflight--
	if s.inflight == 0 && s.drained != nil {
		close(s.drained)
		s.drained = nil
	}
}

// close marks the set closed and waits until its in-flight calls return or
// ctx ends.
func (s *engineSet) close(ctx context.Context) error {
	s.mu.Lock()

	s.closed = true
	if s.inflight == 0 {
		s.mu.Unlock()

		return nil
	}

	if s.drained == nil {
		s.drained = make(chan struct{})
	}

	drained := s.drained
	s.mu.Unlock()

	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("engine calls still running: %w", ctx.Err())
	}
}

type databaseView struct{ s *engineSet }

//nolint:gocritic // req is the by-value DTO defined by the DatabaseEngine contract
func (v databaseView) Provision(ctx context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return config.ProvisionResult{}, err
	}
	defer end()

	return v.s.raw.Database.Provision(ctx, req)
}

func (v databaseView) Deprovision(ctx context.Context, instanceID string) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Database.Deprovision(ctx, instanceID)
}

type cacheView struct{ s *engineSet }

func (v cacheView) Provision(ctx context.Context, req config.CacheProvisionRequest) (config.ProvisionResult, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return config.ProvisionResult{}, err
	}
	defer end()

	return v.s.raw.Cache.Provision(ctx, req)
}

func (v cacheView) Deprovision(ctx context.Context, cacheID string) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Cache.Deprovision(ctx, cacheID)
}

type functionView struct{ s *engineSet }

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (v functionView) Deploy(ctx context.Context, fn config.FunctionDeployment) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Function.Deploy(ctx, fn)
}

func (v functionView) Invoke(ctx context.Context, name string, event []byte) (config.FunctionResult, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return config.FunctionResult{}, err
	}
	defer end()

	return v.s.raw.Function.Invoke(ctx, name, event)
}

func (v functionView) Remove(ctx context.Context, name string) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Function.Remove(ctx, name)
}

type computeView struct{ s *engineSet }

func (v computeView) Provision(ctx context.Context, req config.ComputeProvisionRequest) (config.ComputeProvisionResult, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return config.ComputeProvisionResult{}, err
	}
	defer end()

	return v.s.raw.Compute.Provision(ctx, req)
}

func (v computeView) ConsoleOutput(ctx context.Context, instanceID string) ([]byte, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer end()

	return v.s.raw.Compute.ConsoleOutput(ctx, instanceID)
}

func (v computeView) Deprovision(ctx context.Context, instanceID string) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Compute.Deprovision(ctx, instanceID)
}

type containerView struct{ s *engineSet }

func (v containerView) Run(ctx context.Context, spec config.ContainerRunSpec) (string, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return "", err
	}
	defer end()

	return v.s.raw.Container.Run(ctx, spec)
}

func (v containerView) Status(ctx context.Context, handle string) ([]config.ContainerStatus, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer end()

	return v.s.raw.Container.Status(ctx, handle)
}

func (v containerView) Logs(ctx context.Context, handle, container string, tailLines int) (string, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return "", err
	}
	defer end()

	return v.s.raw.Container.Logs(ctx, handle, container, tailLines)
}

func (v containerView) Exec(ctx context.Context, handle, container string, cmd []string) (config.ExecResult, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return config.ExecResult{}, err
	}
	defer end()

	return v.s.raw.Container.Exec(ctx, handle, container, cmd)
}

func (v containerView) Stop(ctx context.Context, handle string) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Container.Stop(ctx, handle)
}

type storageView struct{ s *engineSet }

//nolint:gocritic // obj is the by-value DTO defined by the StorageEngine contract
func (v storageView) Put(ctx context.Context, obj config.StorageObject) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Storage.Put(ctx, obj)
}

func (v storageView) Get(ctx context.Context, ref config.StorageRef) (config.StorageObject, error) {
	end, err := v.s.enter(ctx)
	if err != nil {
		return config.StorageObject{}, err
	}
	defer end()

	return v.s.raw.Storage.Get(ctx, ref)
}

func (v storageView) Delete(ctx context.Context, ref config.StorageRef) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Storage.Delete(ctx, ref)
}

func (v storageView) Copy(ctx context.Context, dst, src config.StorageRef) error {
	end, err := v.s.enter(ctx)
	if err != nil {
		return err
	}
	defer end()

	return v.s.raw.Storage.Copy(ctx, dst, src)
}
