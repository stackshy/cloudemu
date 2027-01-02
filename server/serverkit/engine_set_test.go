package serverkit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// heldDatabase is a DatabaseEngine whose Provision reports the Gate's writers
// on entered and then blocks until release is closed.
type heldDatabase struct {
	gate    *snapshot.Gate
	entered chan int
	release chan struct{}
}

func newHeldDatabase(gate *snapshot.Gate) *heldDatabase {
	return &heldDatabase{gate: gate, entered: make(chan int, 1), release: make(chan struct{})}
}

func (e *heldDatabase) Provision(context.Context, config.ProvisionRequest) (config.ProvisionResult, error) {
	e.entered <- len(e.gate.Writers())
	<-e.release

	return config.ProvisionResult{}, nil
}

func (*heldDatabase) Deprovision(context.Context, string) error { return nil }

// Engines go in Config.Engines, where the App owns them; one in BaseOptions
// would reach every provider set raw, past the view.
func TestNewRejectsEnginesInBaseOptions(t *testing.T) {
	var rec enginetest.Recorder

	_, err := New(&Config{
		Providers:   []string{"aws"},
		Host:        "127.0.0.1",
		Ports:       map[string]string{"aws": "0"},
		BaseOptions: []config.Option{config.WithDatabaseEngine(rec.Database())},
		Out:         io.Discard,
	})
	if !errors.Is(err, errEnginesInBaseOptions) {
		t.Fatalf("New with an engine in BaseOptions = %v, want %v", err, errEnginesInBaseOptions)
	}
}

func TestEngineSetOptionsGiveViewsForSetEngines(t *testing.T) {
	var rec enginetest.Recorder

	db := rec.Database()
	set := newEngineSet(&Engines{Database: db, Cache: rec.Cache(), Function: rec.Function(),
		Compute: rec.Compute(), Container: rec.Container(), Storage: rec.Storage()})
	o := config.NewOptions(set.options()...)
	ctx := t.Context()

	if o.DatabaseEngine == config.DatabaseEngine(db) {
		t.Fatal("the provider set got the raw database engine, not a view")
	}

	_, _ = o.DatabaseEngine.Provision(ctx, config.ProvisionRequest{})
	_, _ = o.CacheEngine.Provision(ctx, config.CacheProvisionRequest{})
	_, _ = o.FunctionEngine.Invoke(ctx, "f", nil)
	_, _ = o.ComputeEngine.ConsoleOutput(ctx, "i")
	_, _ = o.ContainerEngine.Status(ctx, "h")
	_ = o.StorageEngine.Delete(ctx, config.StorageRef{})

	want := []string{"database.Provision", "cache.Provision", "function.Invoke", "compute.ConsoleOutput", "container.Status", "storage.Delete"}
	if got := rec.Calls(); len(got) != len(want) {
		t.Fatalf("calls through the views = %v, want %v", got, want)
	}

	if opts := newEngineSet(&Engines{Cache: rec.Cache()}).options(); len(opts) != 1 {
		t.Fatalf("a set with one engine gave %d options, want 1", len(opts))
	}
}

func TestEngineSetCallAfterCloseIsUnavailable(t *testing.T) {
	var rec enginetest.Recorder

	set := newEngineSet(&Engines{Database: rec.Database(), Storage: rec.Storage()})
	o := config.NewOptions(set.options()...)

	if err := set.close(t.Context()); err != nil {
		t.Fatal(err)
	}

	_, err := o.DatabaseEngine.Provision(t.Context(), config.ProvisionRequest{})
	if cerrors.GetCode(err) != cerrors.Unavailable {
		t.Fatalf("Provision after close = %v, want Unavailable", err)
	}

	if err := o.StorageEngine.Put(t.Context(), config.StorageObject{}); cerrors.GetCode(err) != cerrors.Unavailable {
		t.Fatalf("Put after close = %v, want Unavailable", err)
	}

	if calls := rec.Calls(); len(calls) != 0 {
		t.Fatalf("a closed set reached the engines: %v", calls)
	}
}

func TestEngineSetCloseWaitsForInFlightCall(t *testing.T) {
	held := newHeldDatabase(snapshot.NewGate(config.RealClock{}))
	set := newEngineSet(&Engines{Database: held})
	o := config.NewOptions(set.options()...)

	go func() { _, _ = o.DatabaseEngine.Provision(context.Background(), config.ProvisionRequest{}) }()

	<-held.entered

	expired, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()

	if err := set.close(expired); err == nil {
		t.Fatal("close returned before the in-flight call ended")
	}

	closed := make(chan error, 1)

	go func() { closed <- set.close(t.Context()) }()

	select {
	case err := <-closed:
		t.Fatalf("close returned %v while a call was still in flight", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(held.release)

	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close = %v after the call ended", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close did not return after the in-flight call ended")
	}
}

// An engine call can take seconds (starting a database), so the view parks
// the caller's write scope during the call and takes it back after.
func TestEngineSetViewsParkTheScope(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	held := newHeldDatabase(gate)
	o := config.NewOptions(newEngineSet(&Engines{Database: held}).options()...)

	ctx, exit := gate.EnterContext(t.Context(), "create db")
	defer exit()

	done := make(chan int, 1)

	go func() {
		_, _ = o.DatabaseEngine.Provision(ctx, config.ProvisionRequest{})
		done <- len(gate.Writers())
	}()

	if n := <-held.entered; n != 0 {
		t.Fatalf("%d writers during the engine call, want the scope parked", n)
	}

	close(held.release)

	if n := <-done; n != 1 {
		t.Fatalf("%d writers after the engine call, want the scope back", n)
	}
}

// Calls race a close: each call either reaches the engine or fails with
// Unavailable, and close returns once every call that got in has ended.
func TestEngineSetConcurrentCallsAndClose(t *testing.T) {
	var rec enginetest.Recorder

	set := newEngineSet(&Engines{Database: rec.Database()})
	o := config.NewOptions(set.options()...)

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed int
	)

	for range 64 {
		wg.Go(func() {
			_, err := o.DatabaseEngine.Provision(context.Background(), config.ProvisionRequest{})
			if err == nil {
				return
			}

			if cerrors.GetCode(err) != cerrors.Unavailable {
				t.Errorf("Provision = %v, want nil or Unavailable", err)
			}

			mu.Lock()
			failed++
			mu.Unlock()
		})
	}

	if err := set.close(t.Context()); err != nil {
		t.Fatal(err)
	}

	wg.Wait()

	if got := rec.Count("database.Provision") + failed; got != 64 {
		t.Fatalf("%d calls reached the engine or failed, want 64", got)
	}
}

// failingCache is a CacheEngine whose Close fails.
type failingCache struct {
	*enginetest.Cache
	err error
}

func (e failingCache) Close() error { return e.err }

// An engine that fails to close is reported and does not keep the others open.
// An engine without a Close is left alone.
func TestEngineCloseErrorReported(t *testing.T) {
	var (
		rec enginetest.Recorder
		out bytes.Buffer
	)

	failed := errors.New("teardown failed")
	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Engines: Engines{
			Cache: failingCache{rec.Cache(), failed}, Database: newHeldDatabase(nil), Function: rec.Function(), Compute: rec.Compute(),
		},
		Out: &out,
	})

	if err := app.engines.closeEngines(); !errors.Is(err, failed) {
		t.Fatalf("closeEngines = %v, want %v", err, failed)
	}

	app.closeEngines(t.Context(), app.providerSet.engineSet)

	if !strings.Contains(out.String(), "warning: closing engines: ") || !strings.Contains(out.String(), failed.Error()) {
		t.Errorf("output = %q, want a warning with the engine's error", out.String())
	}

	for _, call := range []string{"function.Close", "compute.Close"} {
		if n := rec.Count(call); n != 2 {
			t.Errorf("%s ran %d times in 2 closes", call, n)
		}
	}
}

// settingsFunction records the settings of an invocation.
type settingsFunction struct {
	*enginetest.Function
	got config.FunctionSettings
}

func (e *settingsFunction) Invoke(ctx context.Context, _ string, _ []byte) (config.FunctionResult, error) {
	e.got, _ = config.FunctionSettingsFrom(ctx)

	return config.FunctionResult{}, nil
}

// TestEngineSetPassesFunctionSettings checks that a function's current
// settings reach the raw engine through the view a provider set uses.
func TestEngineSetPassesFunctionSettings(t *testing.T) {
	raw := &settingsFunction{}
	view := config.NewOptions(newEngineSet(&Engines{Function: raw}).options()...).FunctionEngine
	want := config.FunctionSettings{Handler: "app.two", Env: map[string]string{"STAGE": "two"}}

	if _, err := view.Invoke(config.WithFunctionSettings(context.Background(), want), "f", nil); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(raw.got, want) {
		t.Errorf("engine got %+v, want %+v", raw.got, want)
	}
}
