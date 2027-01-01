// Package intercept runs the interceptor chain around driver calls. Every
// provider's generated API calls it, for the library and for serve alike.
// With nothing configured the chain is nil and each call goes straight to
// the provider.
package intercept

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Chain is the sorted interceptor list of one provider.
type Chain struct {
	cloud string
	clock config.Clock
	list  []config.Interceptor // sorted by stage
	rec   opdriver.Recorder    // nil when the provider keeps no operation records
}

// New returns the chain for cloud, or nil when it has nothing to do: no
// interceptor and no latency is configured and no option gives it work.
// Interceptors are sorted stably by stage; one with no stage is StageObserve.
func New(o *config.Options, cloud string, opts ...ChainOption) *Chain {
	if o == nil || idle(o, opts) {
		return nil
	}

	c := &Chain{cloud: cloud, clock: o.Clock}
	for _, opt := range opts {
		opt(c)
	}

	list := make([]config.Interceptor, 0, len(o.Interceptors)+len(c.list))

	for _, in := range slices.Concat(o.Interceptors, c.list) {
		if in != nil {
			list = append(list, in)
		}
	}

	if o.Latency > 0 && o.Clock != nil {
		list = append(list, &latencyStep{clock: o.Clock, d: o.Latency})
	}

	if len(list) == 0 && !c.Records() {
		return nil
	}

	slices.SortStableFunc(list, func(a, b config.Interceptor) int { return cmp.Compare(stageOf(a), stageOf(b)) })

	c.list = list

	return c
}

// idle reports whether the options give a chain nothing to do.
func idle(o *config.Options, opts []ChainOption) bool {
	return len(o.Interceptors) == 0 && len(opts) == 0 && o.Latency <= 0
}

// WithInterceptor adds an interceptor of the provider itself. It runs after the
// configured ones of its stage.
func WithInterceptor(in config.Interceptor) ChainOption {
	return func(c *Chain) { c.list = append(c.list, in) }
}

func stageOf(in config.Interceptor) config.Stage {
	if s, ok := in.(config.Staged); ok {
		return s.Stage()
	}

	return config.StageObserve
}

// latencyStep waits config.WithLatency once per call. A call made with a ctx
// that Delay marked does not wait again.
type latencyStep struct {
	clock config.Clock
	d     time.Duration
}

// Stage places the wait inside the observers, so a recorded duration has it.
func (*latencyStep) Stage() config.Stage { return config.StageLatency }

// Intercept waits, then calls the provider. A call whose ctx ends during the
// wait returns ctx.Err() without reaching the provider, unless the method has
// no error result to say so.
func (s *latencyStep) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if Delayed(ctx) {
		return next(ctx)
	}

	ctx, err := Delay(ctx, s.clock, s.d)
	if err != nil && c.CanFail {
		return err
	}

	return next(ctx)
}

// run passes one call through every interceptor to inner.
func (c *Chain) run(ctx context.Context, op config.Op, args func() map[string]any,
	inner func(context.Context, *config.Call) error,
) error {
	call := &config.Call{Op: op, Cloud: c.cloud, Args: noArgs}
	if args != nil {
		call.Args = sync.OnceValue(args)
	}

	if c.clock != nil {
		call.Start = c.clock.Now()
	}

	return c.step(ctx, call, 0, inner)
}

func (c *Chain) step(ctx context.Context, call *config.Call, i int, inner func(context.Context, *config.Call) error) error {
	var err error

	if i == len(c.list) {
		err = inner(ctx, call)
	} else {
		err = c.list[i].Intercept(ctx, call, func(ctx context.Context) error { return c.step(ctx, call, i+1, inner) })
	}

	call.Err = err

	return err
}

func noArgs() map[string]any { return nil }

// Call0 runs a method with no results. Interceptors observe it; an error
// they return has nowhere to go and is dropped.
func Call0(ctx context.Context, c *Chain, op config.Op, args func() map[string]any, fn func(context.Context)) {
	if c == nil {
		fn(ctx)

		return
	}

	_ = c.run(ctx, op, args, func(ctx context.Context, _ *config.Call) error {
		fn(ctx)

		return nil
	})
}

// CallE runs a method whose only result is an error.
func CallE(ctx context.Context, c *Chain, op config.Op, args func() map[string]any, fn func(context.Context) error) error {
	if c == nil {
		return fn(ctx)
	}

	return c.run(ctx, op, args, func(ctx context.Context, _ *config.Call) error { return fn(ctx) })
}

// Call1 runs a method returning a value and an error.
func Call1[T any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) (T, error),
) (T, error) {
	if c == nil {
		return fn(ctx)
	}

	var out T

	err := c.run(ctx, op, args, func(ctx context.Context, call *config.Call) error {
		var err error

		out, err = fn(ctx)
		call.Result = out

		return err
	})

	return out, err
}

// Call1N runs a method returning one value and no error. When an
// interceptor stops the call, the zero value is returned.
func Call1N[T any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any, fn func(context.Context) T) T {
	if c == nil {
		return fn(ctx)
	}

	var out T

	_ = c.run(ctx, op, args, func(ctx context.Context, call *config.Call) error {
		out = fn(ctx)
		call.Result = out

		return nil
	})

	return out
}

// Call2 runs a method returning two values and an error.
func Call2[T, U any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) (T, U, error),
) (t T, u U, err error) {
	if c == nil {
		return fn(ctx)
	}

	// Locals, not the named results, so the nil path above allocates nothing.
	var (
		rt T
		ru U
	)

	err = c.run(ctx, op, args, func(ctx context.Context, call *config.Call) error {
		var perr error

		rt, ru, perr = fn(ctx)
		call.Result = []any{rt, ru}

		return perr
	})

	return rt, ru, err
}

// Call2N runs a method returning two values and no error, such as a lookup
// with a found flag.
func Call2N[T, U any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) (T, U),
) (t T, u U) {
	if c == nil {
		return fn(ctx)
	}

	var (
		rt T
		ru U
	)

	_ = c.run(ctx, op, args, func(ctx context.Context, call *config.Call) error {
		rt, ru = fn(ctx)
		call.Result = []any{rt, ru}

		return nil
	})

	return rt, ru
}

// Call3 runs a method returning three values and an error.
func Call3[T, U, V any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) (T, U, V, error),
) (t T, u U, v V, err error) {
	if c == nil {
		return fn(ctx)
	}

	var (
		rt T
		ru U
		rv V
	)

	err = c.run(ctx, op, args, func(ctx context.Context, call *config.Call) error {
		var perr error

		rt, ru, rv, perr = fn(ctx)
		call.Result = []any{rt, ru, rv}

		return perr
	})

	return rt, ru, rv, err
}

type requestKey struct{}

// WithRequest marks ctx as one request for Once and PerRequest. The wire server
// marks each request it serves; a library call without the mark is a request of
// its own. A ctx already marked is returned as is.
func WithRequest(ctx context.Context) context.Context {
	if _, ok := ctx.Value(requestKey{}).(*sync.Map); ok {
		return ctx
	}

	// The keys Once has seen and the answers PerRequest has given in this
	// request; dropped with the request.
	return context.WithValue(ctx, requestKey{}, &sync.Map{})
}

// NewRequest marks ctx as a request of its own, even when it is already marked:
// for a request that carries several independent calls, such as a batch.
func NewRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestKey{}, &sync.Map{})
}

// Once reports whether this is the first call for key in the request ctx
// belongs to, so a rate limit counts a request once however many driver
// calls it makes. Without a request mark it is always true. key must be
// comparable.
func Once(ctx context.Context, key any) bool {
	seen, ok := ctx.Value(requestKey{}).(*sync.Map)
	if !ok {
		return true
	}

	_, loaded := seen.LoadOrStore(key, struct{}{})

	return !loaded
}

// PerRequest returns the answer of fn for key in the request ctx belongs to.
// fn runs at the first call of the request and its answer holds for the rest of
// it, so a request refused once stays refused. Without a request mark fn runs
// on every call. key must be comparable.
func PerRequest(ctx context.Context, key any, fn func() error) error {
	seen, ok := ctx.Value(requestKey{}).(*sync.Map)
	if !ok {
		return fn()
	}

	answer, _ := seen.LoadOrStore(answerKey{key}, sync.OnceValue(fn))

	return answer.(func() error)()
}

// answerKey keeps the answers of PerRequest apart from the keys of Once.
type answerKey struct{ key any }
