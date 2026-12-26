package intercept

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// probe records its name on entry and can stop the chain with an error.
type probe struct {
	name  string
	stage *config.Stage
	log   *[]string
	fail  error
}

func (p *probe) Intercept(ctx context.Context, _ *config.Call, next func(context.Context) error) error {
	*p.log = append(*p.log, p.name)

	if p.fail != nil {
		return p.fail
	}

	return next(ctx)
}

// staged is a probe that declares a stage.
type staged struct{ *probe }

func (s staged) Stage() config.Stage { return *s.stage }

func newProbe(name string, stage *config.Stage, log *[]string) config.Interceptor {
	p := &probe{name: name, stage: stage, log: log}
	if stage == nil {
		return p
	}

	return staged{p}
}

// spy keeps what it saw of every call.
type spy struct {
	mu    sync.Mutex
	stage config.Stage
	calls []config.Call
	errs  []error
}

func (s *spy) Stage() config.Stage { return s.stage }

func (s *spy) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	err := next(ctx)

	s.mu.Lock()
	s.calls = append(s.calls, *c)
	s.errs = append(s.errs, err)
	s.mu.Unlock()

	return err
}

// faultFn is a StageFault interceptor built from a function.
type faultFn func(ctx context.Context, c *config.Call, next func(context.Context) error) error

func (f faultFn) Stage() config.Stage { return config.StageFault }

func (f faultFn) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	return f(ctx, c, next)
}

func stagePtr(s config.Stage) *config.Stage { return &s }

func permutations(n int) [][]int {
	if n == 1 {
		return [][]int{{0}}
	}

	var out [][]int

	for _, p := range permutations(n - 1) {
		for i := 0; i <= len(p); i++ {
			q := make([]int, 0, n)
			q = append(q, p[:i]...)
			q = append(q, n-1)
			q = append(q, p[i:]...)
			out = append(out, q)
		}
	}

	return out
}

func TestChainOrderByStage(t *testing.T) {
	type entry struct {
		name  string
		stage *config.Stage
	}

	entries := []entry{
		{"observe-default", nil},
		{"latency", stagePtr(config.StageLatency)},
		{"limit", stagePtr(config.StageLimit)},
		{"fault", stagePtr(config.StageFault)},
		{"observe-explicit", stagePtr(config.StageObserve)},
	}

	for _, perm := range permutations(len(entries)) {
		var log []string

		list := make([]config.Interceptor, 0, len(perm))
		observers := make([]string, 0, 2)

		for _, i := range perm {
			e := entries[i]
			list = append(list, newProbe(e.name, e.stage, &log))

			if e.stage == nil || *e.stage == config.StageObserve {
				observers = append(observers, e.name)
			}
		}

		chain := New(config.NewOptions(config.WithInterceptors(list...)), "aws")
		require.NotNil(t, chain)

		ran := false

		err := CallE(context.Background(), chain, config.Op{Operation: "Op", CanFail: true}, nil,
			func(context.Context) error {
				ran = true

				return nil
			})
		require.NoError(t, err)
		assert.True(t, ran)

		want := append(append([]string{}, observers...), "latency", "limit", "fault")
		assert.Equal(t, want, log, "input order %v", perm)
	}
}

func TestChainObserverSeesFaultError(t *testing.T) {
	injected := cerrors.New(cerrors.Throttled, "slow down")
	rec := &spy{stage: config.StageObserve}
	inj := faultFn(func(context.Context, *config.Call, func(context.Context) error) error { return injected })

	// The injector comes first in the input; the stage sort puts the recorder outside it.
	chain := New(config.NewOptions(config.WithInterceptors(inj, rec)), "aws")
	op := config.Op{Service: "storage", Native: "s3", Operation: "GetObject", CanFail: true}

	ran := false

	out, err := Call1(context.Background(), chain, op, nil, func(context.Context) (*int, error) {
		ran = true

		return new(int), nil
	})

	require.ErrorIs(t, err, injected)
	assert.Nil(t, out)
	assert.False(t, ran, "the provider must not run when a fault stops the call")
	require.Len(t, rec.calls, 1)
	require.ErrorIs(t, rec.errs[0], injected)
	require.ErrorIs(t, rec.calls[0].Err, injected)
	assert.Nil(t, rec.calls[0].Result)
	assert.Equal(t, op, rec.calls[0].Op)
}

func TestChainCallFields(t *testing.T) {
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	rec := &spy{}
	chain := New(config.NewOptions(config.WithClock(config.NewFakeClock(start)), config.WithInterceptors(rec)), "gcp")
	ctx := context.Background()
	op := config.Op{Service: "storage", Native: "gcs", Operation: "Op", CanFail: true}
	boom := cerrors.New(cerrors.NotFound, "missing")

	one, err := Call1(ctx, chain, op, nil, func(context.Context) (string, error) { return "a", nil })
	require.NoError(t, err)
	assert.Equal(t, "a", one)

	t1, u1, err := Call2(ctx, chain, op, nil, func(context.Context) (string, int, error) { return "b", 2, boom })
	require.ErrorIs(t, err, boom)
	assert.Equal(t, "b", t1)
	assert.Equal(t, 2, u1)

	t2, u2, v2, err := Call3(ctx, chain, op, nil, func(context.Context) (string, int, bool, error) { return "c", 3, true, nil })
	require.NoError(t, err)
	assert.Equal(t, []any{"c", 3, true}, []any{t2, u2, v2})

	assert.Equal(t, 4, Call1N(ctx, chain, op, nil, func(context.Context) int { return 4 }))

	t3, u3 := Call2N(ctx, chain, op, nil, func(context.Context) (string, bool) { return "d", true })
	assert.Equal(t, "d", t3)
	assert.True(t, u3)

	require.NoError(t, CallE(ctx, chain, op, nil, func(context.Context) error { return nil }))

	ran := false

	Call0(ctx, chain, op, nil, func(context.Context) { ran = true })
	assert.True(t, ran)

	want := []any{"a", []any{"b", 2}, []any{"c", 3, true}, 4, []any{"d", true}, nil, nil}
	require.Len(t, rec.calls, len(want))

	for i, c := range rec.calls {
		assert.Equal(t, want[i], c.Result, "call %d", i)
		assert.Equal(t, "gcp", c.Cloud)
		assert.Equal(t, start, c.Start)
		assert.Equal(t, op, c.Op)
		assert.Nil(t, c.Args(), "no args builder means nil args")
	}

	require.ErrorIs(t, rec.calls[1].Err, boom)
	assert.NoError(t, rec.calls[0].Err)
}

func TestChainArgsBuiltOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	op := config.Op{Operation: "Op", CanFail: true}

	var built int

	args := func() map[string]any {
		built++

		return map[string]any{"bucket": "b"}
	}
	fn := func(context.Context) error { return nil }

	require.NoError(t, CallE(ctx, nil, op, args, fn))
	assert.Zero(t, built, "a nil chain never builds args")

	chain := New(config.NewOptions(config.WithInterceptors(&spy{})), "aws")
	require.NoError(t, CallE(ctx, chain, op, args, fn))
	assert.Zero(t, built, "no interceptor asked for args")

	var seen []map[string]any

	asker := faultFn(func(ctx context.Context, c *config.Call, next func(context.Context) error) error {
		seen = append(seen, c.Args(), c.Args())

		return next(ctx)
	})
	chain = New(config.NewOptions(config.WithInterceptors(asker, asker)), "aws")
	require.NoError(t, CallE(ctx, chain, op, args, fn))
	assert.Equal(t, 1, built, "args are built once per call however often they are asked for")
	assert.Len(t, seen, 4)
	assert.Equal(t, map[string]any{"bucket": "b"}, seen[3])
}

func TestChainNilWhenNothingConfigured(t *testing.T) {
	assert.Nil(t, New(nil, "aws"))
	assert.Nil(t, New(config.NewOptions(), "aws"))
	assert.Nil(t, New(config.NewOptions(config.WithInterceptors()), "aws"))
	assert.Nil(t, New(config.NewOptions(config.WithInterceptors(nil, nil)), "aws"))
	assert.NotNil(t, New(config.NewOptions(config.WithLatency(time.Millisecond)), "aws"))
	assert.NotNil(t, New(config.NewOptions(config.WithInterceptors(nil, &spy{})), "aws"))
}

func TestChainWithInterceptorsAccumulates(t *testing.T) {
	var log []string

	o := config.NewOptions(
		config.WithInterceptors(newProbe("first", nil, &log)),
		config.WithInterceptors(newProbe("second", nil, &log)),
	)
	require.Len(t, o.Interceptors, 2)

	require.NoError(t, CallE(context.Background(), New(o, "aws"), config.Op{}, nil, func(context.Context) error { return nil }))
	assert.Equal(t, []string{"first", "second"}, log)
}

func TestChainStopWithoutErrorResult(t *testing.T) {
	var log []string

	deny := &probe{name: "deny", log: &log, fail: cerrors.New(cerrors.PermissionDenied, "denied")}
	chain := New(config.NewOptions(config.WithInterceptors(deny)), "aws")
	ctx := context.Background()
	op := config.Op{Operation: "Lookup"}
	ran := false

	assert.Zero(t, Call1N(ctx, chain, op, nil, func(context.Context) int {
		ran = true

		return 7
	}))

	got, found := Call2N(ctx, chain, op, nil, func(context.Context) (string, bool) {
		ran = true

		return "x", true
	})
	assert.Empty(t, got)
	assert.False(t, found)

	Call0(ctx, chain, op, nil, func(context.Context) { ran = true })

	assert.False(t, ran, "a stopped call never reaches the provider")
	assert.Equal(t, []string{"deny", "deny", "deny"}, log)
}

func TestChainPassesContext(t *testing.T) {
	type key struct{}

	wrap := faultFn(func(ctx context.Context, _ *config.Call, next func(context.Context) error) error {
		return next(context.WithValue(ctx, key{}, "marked"))
	})
	chain := New(config.NewOptions(config.WithInterceptors(wrap)), "aws")

	got, err := Call1(context.Background(), chain, config.Op{CanFail: true}, nil, func(ctx context.Context) (any, error) {
		return ctx.Value(key{}), nil
	})
	require.NoError(t, err)
	assert.Equal(t, "marked", got)
}

func TestChainConcurrent(t *testing.T) {
	const (
		workers = 8
		calls   = 500
	)

	var entered, failed atomic.Int64

	counter := faultFn(func(ctx context.Context, c *config.Call, next func(context.Context) error) error {
		entered.Add(1)

		if c.Args()["n"].(int)%2 == 1 {
			failed.Add(1)

			return cerrors.New(cerrors.Unavailable, "odd")
		}

		return next(ctx)
	})
	rec := &spy{}
	chain := New(config.NewOptions(config.WithInterceptors(counter, rec)), "aws")

	var (
		wg       sync.WaitGroup
		provider atomic.Int64
	)

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range calls {
				n := w*calls + i
				_, _ = Call1(context.Background(), chain, config.Op{Operation: "Op", CanFail: true},
					func() map[string]any { return map[string]any{"n": n} },
					func(context.Context) (int, error) {
						provider.Add(1)

						return n, nil
					})
			}
		}()
	}

	wg.Wait()

	total := int64(workers * calls)
	assert.Equal(t, total, entered.Load())
	assert.Equal(t, total/2, failed.Load())
	assert.Equal(t, total/2, provider.Load())
	assert.Len(t, rec.calls, int(total))
}

func TestOnce(t *testing.T) {
	plain := context.Background()
	assert.True(t, Once(plain, "limit"))
	assert.True(t, Once(plain, "limit"), "a call outside a request is a request of its own")

	req := WithRequest(context.Background())
	assert.True(t, Once(req, "limit"))
	assert.False(t, Once(req, "limit"))
	assert.True(t, Once(req, "other"), "keys are counted apart")

	type key struct{}

	child := context.WithValue(req, key{}, 1)
	assert.False(t, Once(child, "limit"), "a derived context is the same request")
	assert.False(t, Once(WithRequest(child), "limit"), "marking a request again keeps it")

	assert.True(t, Once(WithRequest(context.Background()), "limit"), "another request starts fresh")
}

func TestOnceConcurrent(t *testing.T) {
	req := WithRequest(context.Background())

	var (
		wg    sync.WaitGroup
		first atomic.Int64
	)

	for range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range 100 {
				if Once(req, "limit") {
					first.Add(1)
				}
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, int64(1), first.Load())
}

// TestPerRequest: fn answers once per key and request, and its answer holds for
// the calls after it.
func TestPerRequest(t *testing.T) {
	refused := errors.New("refused")

	var asked atomic.Int64

	fn := func() error {
		if asked.Add(1) == 1 {
			return nil
		}

		return refused
	}

	allowed := WithRequest(context.Background())
	stopped := WithRequest(context.Background())

	require.NoError(t, PerRequest(allowed, "limit", fn))

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			assert.NoError(t, PerRequest(allowed, "limit", fn))
			assert.Equal(t, refused, PerRequest(stopped, "limit", fn))
		}()
	}

	wg.Wait()
	assert.Equal(t, int64(2), asked.Load())

	assert.True(t, Once(allowed, "limit"), "Once has keys of its own")
	assert.Equal(t, refused, PerRequest(allowed, "another", fn))
	assert.Equal(t, refused, PerRequest(context.Background(), "limit", fn), "without a mark every call asks")
	assert.Equal(t, int64(4), asked.Load())
}

// nilChainAllocBound is the most a nil chain may allocate per call: the
// generated API calls the provider directly, so the helpers add nothing.
const nilChainAllocBound = 0

func TestNilChainAllocs(t *testing.T) {
	ctx := context.Background()
	op := config.Op{Service: "storage", Native: "s3", Operation: "GetObject", CanFail: true}
	args := func() map[string]any { return map[string]any{"bucket": "b"} }
	fnE := func(context.Context) error { return nil }
	fn1 := func(context.Context) (int, error) { return 1, nil }
	fn1N := func(context.Context) int { return 1 }
	fn2 := func(context.Context) (int, int, error) { return 1, 2, nil }
	fn2N := func(context.Context) (int, bool) { return 1, true }
	fn3 := func(context.Context) (int, int, int, error) { return 1, 2, 3, nil }
	fn0 := func(context.Context) {}

	var chain *Chain

	empty := config.NewOptions()

	cases := map[string]func(){
		"Call0":  func() { Call0(ctx, chain, op, args, fn0) },
		"CallE":  func() { _ = CallE(ctx, chain, op, args, fnE) },
		"Call1":  func() { _, _ = Call1(ctx, chain, op, args, fn1) },
		"Call1N": func() { _ = Call1N(ctx, chain, op, args, fn1N) },
		"Call2":  func() { _, _, _ = Call2(ctx, chain, op, args, fn2) },
		"Call2N": func() { _, _ = Call2N(ctx, chain, op, args, fn2N) },
		"Call3":  func() { _, _, _, _ = Call3(ctx, chain, op, args, fn3) },
		"New":    func() { _ = New(empty, "aws") },
	}

	for name, run := range cases {
		allocs := testing.AllocsPerRun(100, run)
		assert.LessOrEqual(t, allocs, float64(nilChainAllocBound), name)
	}
}
