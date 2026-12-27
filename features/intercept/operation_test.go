package intercept_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/features/intercept/internal/opfixture"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture is the opfixture API on a chain that records.
type fixture struct {
	api       *opfixture.API
	records   *operations.Mock
	described atomic.Int64
}

func newFixture(list ...config.Interceptor) *fixture {
	f := &fixture{records: operations.New(config.RealClock{}, operations.Limits{})}
	chain := intercept.New(config.NewOptions(config.WithInterceptors(list...)), "gcp", intercept.WithOperations(f.records))
	f.api = opfixture.NewAPI(f.mock(), chain, "fixture")

	return f
}

func (f *fixture) mock() *opfixture.Mock {
	return opfixture.New(f.records, func() { f.described.Add(1) })
}

// names are the recorded operations, in creation order.
func (f *fixture) names(t *testing.T) []string {
	t.Helper()

	list, err := f.records.ListOperations(t.Context(), "", opdriver.Filter{})
	require.NoError(t, err)

	names := make([]string, 0, len(list))
	for i := range list {
		names = append(names, list[i].Name)
	}

	return names
}

// interceptorFunc is an interceptor that declares no stage.
type interceptorFunc func(ctx context.Context, c *config.Call, next func(context.Context) error) error

func (f interceptorFunc) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	return f(ctx, c, next)
}

// lateInterceptor declares the operation stage itself.
type lateInterceptor struct{ interceptorFunc }

func (lateInterceptor) Stage() config.Stage { return config.StageOperation }

func TestOperationStageRecordsSuccess(t *testing.T) {
	var seen config.Call

	f := newFixture(interceptorFunc(func(ctx context.Context, c *config.Call, next func(context.Context) error) error {
		err := next(ctx)
		seen = *c

		return err
	}))
	ctx := opdriver.WithSlot(t.Context())

	w, err := f.api.CreateWidget(ctx, opfixture.WidgetConfig{Name: "w1", Operation: "op-1"})
	require.NoError(t, err)
	assert.Equal(t, &opfixture.Widget{Name: "w1"}, w)

	inSlot, ok := opdriver.SlotFrom(ctx).Operation()
	require.True(t, ok, "the slot is filled")

	op, err := f.records.GetOperation(ctx, "op-1")
	require.NoError(t, err)
	assert.Equal(t, *op, inSlot)
	assert.Equal(t, opdriver.KindLRO, op.Kind, "the kind comes from the marker")
	assert.Equal(t, opfixture.Service, op.Service)
	assert.JSONEq(t, `{"name":"w1"}`, string(op.Result), "the describe method gets the provider's result")

	assert.Equal(t, opdriver.KindLRO, seen.OpKind)
	assert.Equal(t, w, seen.Result)
}

// TestOperationStageOnlyAfterSuccess: neither the provider's error nor one of
// an interceptor around the step leaves a record, and an interceptor that
// answers in the provider's place leaves none either.
func TestOperationStageOnlyAfterSuccess(t *testing.T) {
	injected := cerrors.New(cerrors.Unavailable, "injected")
	inject := func(context.Context, *config.Call, func(context.Context) error) error { return injected }
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)
	engine.Apply(chaos.ServiceOutage("opfixture", time.Hour))

	for _, tc := range []struct {
		name  string
		chain []config.Interceptor
		cfg   opfixture.WidgetConfig
	}{
		{"provider error", nil, opfixture.WidgetConfig{Operation: "op-1"}},
		{"injected error", []config.Interceptor{interceptorFunc(inject)}, opfixture.WidgetConfig{Name: "w1", Operation: "op-1"}},
		{
			"error in the operation stage", []config.Interceptor{lateInterceptor{inject}},
			opfixture.WidgetConfig{Name: "w1", Operation: "op-1"},
		},
		{"chaos outage", []config.Interceptor{engine}, opfixture.WidgetConfig{Name: "w1", Operation: "op-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(tc.chain...)
			ctx := opdriver.WithSlot(t.Context())

			_, err := f.api.CreateWidget(ctx, tc.cfg)
			require.Error(t, err)
			assert.Empty(t, f.names(t))
			assert.Zero(t, f.described.Load(), "describe runs only after success")

			_, filled := opdriver.SlotFrom(ctx).Operation()
			assert.False(t, filled)
		})
	}
}

func TestOperationStageSynchronousCase(t *testing.T) {
	f := newFixture()
	ctx := opdriver.WithSlot(t.Context())

	w, err := f.api.CreateWidget(ctx, opfixture.WidgetConfig{Name: "w1", Operation: "op-1", Small: true})
	require.NoError(t, err)
	assert.Equal(t, "w1", w.Name)
	assert.Equal(t, int64(1), f.described.Load())
	assert.Empty(t, f.names(t))

	_, filled := opdriver.SlotFrom(ctx).Operation()
	assert.False(t, filled)
}

// TestOperationStageInvalidStart: a describe method that answers a record the
// registry refuses is a bug of the provider, not a failure of its caller.
func TestOperationStageInvalidStart(t *testing.T) {
	var logged bytes.Buffer

	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f := newFixture()

	w, err := f.api.CreateWidget(t.Context(), opfixture.WidgetConfig{Name: "w1"})
	require.NoError(t, err)
	assert.Equal(t, "w1", w.Name)
	assert.Empty(t, f.names(t))
	assert.Contains(t, logged.String(), "operation not recorded")
	assert.Contains(t, logged.String(), "operation=CreateWidget")
}

// TestOperationStageLeavesUnmarkedMethods: a method that returns its operation
// recorded it itself, once.
func TestOperationStageLeavesUnmarkedMethods(t *testing.T) {
	f := newFixture()
	ctx := opdriver.WithSlot(t.Context())

	op, err := f.api.ImportWidget(ctx, opfixture.WidgetConfig{Name: "w1", Operation: "op-1"})
	require.NoError(t, err)
	assert.Equal(t, "op-1", op.Name)
	assert.Equal(t, []string{"op-1"}, f.names(t))

	_, filled := opdriver.SlotFrom(ctx).Operation()
	assert.False(t, filled, "the handler has the operation from the driver call")
}

func TestOperationSlotFilledOnce(t *testing.T) {
	f := newFixture()
	ctx := opdriver.WithSlot(t.Context())

	for _, id := range []string{"1", "2"} {
		w, err := f.api.CreateWidget(ctx, opfixture.WidgetConfig{Name: "w" + id, Operation: "op-" + id})
		require.NoError(t, err)
		assert.Equal(t, "w"+id, w.Name)
	}

	op, _ := opdriver.SlotFrom(ctx).Operation()
	assert.Equal(t, "op-1", op.Name)
	assert.Equal(t, []string{"op-1"}, f.names(t), "one request, one operation")

	// The next request has its own slot.
	_, err := f.api.CreateWidget(opdriver.WithSlot(ctx), opfixture.WidgetConfig{Name: "w3", Operation: "op-3"})
	require.NoError(t, err)
	assert.Equal(t, []string{"op-1", "op-3"}, f.names(t))
}

// TestOperationSlotAbsentInLibraryCall: without a slot the result is the same
// and every call leaves its record.
func TestOperationSlotAbsentInLibraryCall(t *testing.T) {
	f := newFixture()

	for _, id := range []string{"1", "2"} {
		w, err := f.api.CreateWidget(t.Context(), opfixture.WidgetConfig{Name: "w" + id, Operation: "op-" + id})
		require.NoError(t, err)
		assert.Equal(t, &opfixture.Widget{Name: "w" + id}, w)
	}

	assert.Equal(t, []string{"op-1", "op-2"}, f.names(t))
}

// TestMarkedWithoutRecorderIsInert: with no registry a marked method behaves
// like an unmarked one.
func TestMarkedWithoutRecorderIsInert(t *testing.T) {
	calls := 0
	count := interceptorFunc(func(ctx context.Context, _ *config.Call, next func(context.Context) error) error {
		calls++

		return next(ctx)
	})

	for _, tc := range []struct {
		name  string
		chain *intercept.Chain
		calls int
	}{
		{"nil chain", intercept.New(config.NewOptions(), "azure"), 0},
		{"chain without a recorder", intercept.New(config.NewOptions(config.WithInterceptors(count)), "azure"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.calls == 0, tc.chain == nil)
			assert.False(t, tc.chain.Records())

			calls = 0
			f := newFixture()
			api := opfixture.NewAPI(f.mock(), tc.chain, "fixture")
			ctx := opdriver.WithSlot(t.Context())

			w, err := api.CreateWidget(ctx, opfixture.WidgetConfig{Name: "w1", Operation: "op-1"})
			require.NoError(t, err)
			assert.Equal(t, "w1", w.Name)

			_, err = api.CreateWidget(ctx, opfixture.WidgetConfig{})
			require.Error(t, err)

			assert.Equal(t, 2*tc.calls, calls)
			assert.Zero(t, f.described.Load(), "describe is never called")
			assert.Empty(t, f.names(t))

			_, filled := opdriver.SlotFrom(ctx).Operation()
			assert.False(t, filled)
		})
	}
}

// TestOperationStageHelpers runs the helper of every result list with a chain
// that records and without one.
func TestOperationStageHelpers(t *testing.T) {
	ctx := t.Context()
	boom := cerrors.New(cerrors.NotFound, "missing")
	op := config.Op{Operation: "Op", OpKind: opdriver.KindCompute}

	start := func(results ...any) (opdriver.Start, bool) {
		target, err := json.Marshal(results)

		return opdriver.Start{Name: "op", Target: string(target)}, err == nil
	}

	for _, tc := range []struct {
		name   string
		call   func(c *intercept.Chain, fail error) ([]any, error)
		target string
	}{
		{"Call0Op", func(c *intercept.Chain, _ error) ([]any, error) {
			ran := false
			intercept.Call0Op(ctx, c, op, nil, func(context.Context) { ran = true },
				func(context.Context) (opdriver.Start, bool) { return start(ran) })

			return []any{ran}, nil
		}, "[true]"},
		{"CallEOp", func(c *intercept.Chain, fail error) ([]any, error) {
			return nil, intercept.CallEOp(ctx, c, op, nil, func(context.Context) error { return fail },
				func(context.Context) (opdriver.Start, bool) { return start() })
		}, "null"},
		{"Call1Op", func(c *intercept.Chain, fail error) ([]any, error) {
			a, err := intercept.Call1Op(ctx, c, op, nil, func(context.Context) (string, error) { return "a", fail },
				func(_ context.Context, a string) (opdriver.Start, bool) { return start(a) })

			return []any{a}, err
		}, `["a"]`},
		{"Call1NOp", func(c *intercept.Chain, _ error) ([]any, error) {
			a := intercept.Call1NOp(ctx, c, op, nil, func(context.Context) string { return "a" },
				func(_ context.Context, a string) (opdriver.Start, bool) { return start(a) })

			return []any{a}, nil
		}, `["a"]`},
		{"Call2Op", func(c *intercept.Chain, fail error) ([]any, error) {
			a, b, err := intercept.Call2Op(ctx, c, op, nil, func(context.Context) (string, int, error) { return "a", 2, fail },
				func(_ context.Context, a string, b int) (opdriver.Start, bool) { return start(a, b) })

			return []any{a, b}, err
		}, `["a",2]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			records := intercept.New(config.NewOptions(), "gcp", intercept.WithOperations(f.records))
			require.True(t, records.Records())

			plain, err := tc.call(nil, nil)
			require.NoError(t, err)

			if tc.name != "Call0Op" && tc.name != "Call1NOp" {
				_, err = tc.call(records, boom)
				require.ErrorIs(t, err, boom)
			}

			assert.Empty(t, f.names(t))

			got, err := tc.call(records, nil)
			require.NoError(t, err)
			assert.Equal(t, plain, got)

			rec, err := f.records.GetOperation(ctx, "op")
			require.NoError(t, err)
			assert.Equal(t, opdriver.KindCompute, rec.Kind)
			assert.Equal(t, tc.target, rec.Target, "describe gets the results")
		})
	}
}

// TestOperationStageConcurrent: requests share the chain and the registry,
// and each gets the operation of its own call.
func TestOperationStageConcurrent(t *testing.T) {
	const (
		workers = 8
		calls   = 200
	)

	f := newFixture()

	var wg sync.WaitGroup

	for i := range workers {
		wg.Go(func() {
			for j := range calls {
				name := fmt.Sprintf("op-%d-%d", i, j)
				ctx := opdriver.WithSlot(t.Context())

				w, err := f.api.CreateWidget(ctx, opfixture.WidgetConfig{Name: name, Operation: name})
				if !assert.NoError(t, err) || !assert.Equal(t, name, w.Name) {
					return
				}

				op, _ := opdriver.SlotFrom(ctx).Operation()
				if !assert.Equal(t, name, op.Name) || !assert.Equal(t, name, op.Target) {
					return
				}
			}
		})
	}

	wg.Wait()
	assert.Len(t, f.names(t), workers*calls)
}

// TestOperationStageNestedCall: a call run on the way of another one leaves a
// record where the cloud lists its operations, and none on Azure, where only
// the URL of the outer call reaches a client. A library call has no outer one.
func TestOperationStageNestedCall(t *testing.T) {
	for _, kind := range opdriver.Kinds() {
		f := newFixture()

		_, err := f.api.CreateWidget(t.Context(), opfixture.WidgetConfig{Name: "w1", Operation: "library", Kind: kind})
		require.NoError(t, err)

		_, err = f.api.CreateWidget(opdriver.WithoutSlot(opdriver.WithSlot(t.Context())),
			opfixture.WidgetConfig{Name: "w2", Operation: "nested", Kind: kind})
		require.NoError(t, err)

		want := []string{"library", "nested"}
		if kind == opdriver.KindARM || kind == opdriver.KindARMOpLocation {
			want = want[:1]
		}

		assert.Equal(t, want, f.names(t), kind)
	}
}
