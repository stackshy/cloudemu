// Package enginetest has recording engines for the six engine interfaces of
// config, for tests that check who calls an engine and when. Every engine also
// implements io.Closer and config.EngineResetter. It exists only for tests.
package enginetest

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// loopback is the address the recording engines report.
const loopback = "127.0.0.1"

// errNotFound is what Storage returns for bytes it does not hold.
var errNotFound = cerrors.New(cerrors.NotFound, "enginetest: no such object")

// Recorder keeps the calls of every engine built on it, in order, as
// "<engine>.<method>" such as "database.Provision".
type Recorder struct {
	// Host is the address the database, cache and compute engines report.
	// Empty means 127.0.0.1, and no address for an instance.
	Host string

	mu       sync.Mutex
	calls    []string
	requests []any
	held     *held

	failDeprovision bool
}

// request keeps what an engine was asked to start.
func (r *Recorder) request(req any) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.requests = append(r.requests, req)
}

// Requests returns what the engines were asked to start: the argument of each
// Provision, Deploy and Run.
func (r *Recorder) Requests() []any {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.requests)
}

func (r *Recorder) record(name string) {
	r.mu.Lock()
	r.calls = append(r.calls, name)

	h := r.held
	if h == nil || h.name != name {
		r.mu.Unlock()

		return
	}

	r.held = nil
	r.mu.Unlock()

	close(h.entered)
	<-h.release
}

// Calls returns a copy of the calls so far.
func (r *Recorder) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.calls)
}

// Count returns how many calls named name were made.
func (r *Recorder) Count(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := 0

	for _, c := range r.calls {
		if c == name {
			n++
		}
	}

	return n
}

// Database returns a recording database engine on r.
func (r *Recorder) Database() *Database { return &Database{r} }

// Cache returns a recording cache engine on r.
func (r *Recorder) Cache() *Cache { return &Cache{r} }

// Function returns a recording function engine on r.
func (r *Recorder) Function() *Function { return &Function{r} }

// Compute returns a recording compute engine on r.
func (r *Recorder) Compute() *Compute { return &Compute{r} }

// Container returns a recording container engine on r.
func (r *Recorder) Container() *Container { return &Container{r} }

// Storage returns a recording storage engine on r.
func (r *Recorder) Storage() *Storage { return &Storage{r: r} }

// Options returns the six With<X>Engine options with recording engines on r.
func (r *Recorder) Options() []config.Option {
	return []config.Option{
		config.WithDatabaseEngine(r.Database()), config.WithCacheEngine(r.Cache()), config.WithFunctionEngine(r.Function()),
		config.WithComputeEngine(r.Compute()), config.WithContainerEngine(r.Container()), config.WithStorageEngine(r.Storage()),
	}
}

// Database is a recording config.DatabaseEngine.
type Database struct{ r *Recorder }

//nolint:gocritic // hugeParam: the engine interface takes the request by value.
func (e *Database) Provision(_ context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	e.r.request(req)
	e.r.record("database.Provision")

	return config.ProvisionResult{Host: cmp.Or(e.r.Host, loopback), Port: 5432}, nil
}

func (e *Database) Deprovision(context.Context, string) error {
	e.r.record("database.Deprovision")

	return e.r.deprovisionErr()
}

// ResetEngine records the call.
func (e *Database) ResetEngine(context.Context) error {
	e.r.record("database.ResetEngine")

	return nil
}

// Close records the call.
func (e *Database) Close() error {
	e.r.record("database.Close")

	return nil
}

// Cache is a recording config.CacheEngine.
type Cache struct{ r *Recorder }

func (e *Cache) Provision(_ context.Context, req config.CacheProvisionRequest) (config.ProvisionResult, error) {
	e.r.request(req)
	e.r.record("cache.Provision")

	return config.ProvisionResult{Host: cmp.Or(e.r.Host, loopback), Port: 6379}, nil
}

func (e *Cache) Deprovision(context.Context, string) error {
	e.r.record("cache.Deprovision")

	return e.r.deprovisionErr()
}

// ResetEngine records the call.
func (e *Cache) ResetEngine(context.Context) error {
	e.r.record("cache.ResetEngine")

	return nil
}

// Close records the call.
func (e *Cache) Close() error {
	e.r.record("cache.Close")

	return nil
}

// Function is a recording config.FunctionEngine.
type Function struct{ r *Recorder }

//nolint:gocritic // hugeParam: the engine interface takes the request by value.
func (e *Function) Deploy(_ context.Context, req config.FunctionDeployment) error {
	e.r.request(req)
	e.r.record("function.Deploy")

	return nil
}

func (e *Function) Invoke(context.Context, string, []byte) (config.FunctionResult, error) {
	e.r.record("function.Invoke")

	return config.FunctionResult{Payload: []byte("{}")}, nil
}

func (e *Function) Remove(context.Context, string) error {
	e.r.record("function.Remove")

	return nil
}

// ResetEngine records the call.
func (e *Function) ResetEngine(context.Context) error {
	e.r.record("function.ResetEngine")

	return nil
}

// Close records the call.
func (e *Function) Close() error {
	e.r.record("function.Close")

	return nil
}

// Compute is a recording config.ComputeEngine.
type Compute struct{ r *Recorder }

func (e *Compute) Provision(_ context.Context, req config.ComputeProvisionRequest) (config.ComputeProvisionResult, error) {
	e.r.request(req)
	e.r.record("compute.Provision")

	return config.ComputeProvisionResult{IP: e.r.Host}, nil
}

func (e *Compute) ConsoleOutput(context.Context, string) ([]byte, error) {
	e.r.record("compute.ConsoleOutput")

	return nil, nil
}

func (e *Compute) Deprovision(context.Context, string) error {
	e.r.record("compute.Deprovision")

	return nil
}

// ResetEngine records the call.
func (e *Compute) ResetEngine(context.Context) error {
	e.r.record("compute.ResetEngine")

	return nil
}

// Close records the call.
func (e *Compute) Close() error {
	e.r.record("compute.Close")

	return nil
}

// Container is a recording config.ContainerEngine.
type Container struct{ r *Recorder }

func (e *Container) Run(_ context.Context, spec config.ContainerRunSpec) (string, error) {
	e.r.request(spec)
	e.r.record("container.Run")

	return "handle-" + spec.Name, nil
}

func (e *Container) Status(_ context.Context, _ string) ([]config.ContainerStatus, error) {
	e.r.record("container.Status")

	return nil, nil
}

func (e *Container) Logs(context.Context, string, string, int) (string, error) {
	e.r.record("container.Logs")

	return "", nil
}

func (e *Container) Exec(context.Context, string, string, []string) (config.ExecResult, error) {
	e.r.record("container.Exec")

	return config.ExecResult{}, nil
}

func (e *Container) Stop(context.Context, string) error {
	e.r.record("container.Stop")

	return nil
}

// ResetEngine records the call.
func (e *Container) ResetEngine(context.Context) error {
	e.r.record("container.ResetEngine")

	return nil
}

// Close records the call.
func (e *Container) Close() error {
	e.r.record("container.Close")

	return nil
}

// Storage is a recording config.StorageEngine that keeps the bytes it is
// given, so a read after a write returns them.
type Storage struct {
	r *Recorder

	mu   sync.Mutex
	objs map[config.StorageRef]config.StorageObject
}

// Objects returns Refs without the versions: whose bytes the engine holds.
func (e *Storage) Objects() []config.StorageRef {
	refs := e.Refs()
	for i := range refs {
		refs[i].Version = ""
	}

	return refs
}

// Refs returns the references of the bytes the engine holds, in no set order.
func (e *Storage) Refs() []config.StorageRef {
	e.mu.Lock()
	defer e.mu.Unlock()

	return slices.Collect(maps.Keys(e.objs))
}

//nolint:gocritic // obj is the by-value DTO defined by the StorageEngine contract
func (e *Storage) Put(_ context.Context, obj config.StorageObject) error {
	e.r.record("storage.Put")

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.objs == nil {
		e.objs = map[config.StorageRef]config.StorageObject{}
	}

	obj.Data = slices.Clone(obj.Data)
	e.objs[config.StorageRef{Namespace: obj.Namespace, Bucket: obj.Bucket, Key: obj.Key, Version: obj.Version}] = obj

	return nil
}

func (e *Storage) Get(_ context.Context, ref config.StorageRef) (config.StorageObject, error) {
	e.r.record("storage.Get")

	e.mu.Lock()
	defer e.mu.Unlock()

	obj, ok := e.objs[ref]
	if !ok {
		return config.StorageObject{}, errNotFound
	}

	obj.Data = slices.Clone(obj.Data)

	return obj, nil
}

func (e *Storage) Delete(_ context.Context, ref config.StorageRef) error {
	e.r.record("storage.Delete")

	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.objs, ref)

	return nil
}

func (e *Storage) Copy(_ context.Context, dst, src config.StorageRef) error {
	e.r.record("storage.Copy")

	e.mu.Lock()
	defer e.mu.Unlock()

	obj, ok := e.objs[src]
	if !ok {
		return errNotFound
	}

	obj.Namespace, obj.Bucket, obj.Key, obj.Version = dst.Namespace, dst.Bucket, dst.Key, dst.Version
	e.objs[dst] = obj

	return nil
}

// ResetEngine records the call.
func (e *Storage) ResetEngine(context.Context) error {
	e.r.record("storage.ResetEngine")

	return nil
}

// Close records the call.
func (e *Storage) Close() error {
	e.r.record("storage.Close")

	return nil
}
