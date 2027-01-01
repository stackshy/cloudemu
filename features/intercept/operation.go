package intercept

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"github.com/stackshy/cloudemu/v2/config"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// ChainOption configures a provider's chain.
type ChainOption func(*Chain)

// WithOperations gives the chain the registry that keeps the provider's
// long-running operations. Every method marked //cloudemu:operation then
// leaves a record of each call that succeeds. Without it a marked method
// behaves like any other.
func WithOperations(rec opdriver.Recorder) ChainOption {
	return func(c *Chain) { c.rec = rec }
}

// Records reports whether the chain records long-running operations.
func (c *Chain) Records() bool { return c != nil && c.rec != nil }

// describeFunc describes the operation of a call that succeeded. ok is false
// for a call the cloud answers without one.
type describeFunc func(ctx context.Context) (s opdriver.Start, ok bool)

// recording is c with the operation step as its last one. It is built for one
// call: describe reads that call's results.
func (c *Chain) recording(describe describeFunc) *Chain {
	r := *c
	r.list = append(slices.Clip(c.list), operationStep{rec: c.rec, describe: describe})

	return &r
}

// operationStep records the operation of one call once the provider returned
// success. A failed call, whether by the provider or by an interceptor
// around the step, leaves none.
type operationStep struct {
	rec      opdriver.Recorder
	describe describeFunc
}

func (operationStep) Stage() config.Stage { return config.StageOperation }

func (s operationStep) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if err := next(ctx); err != nil {
		return err
	}

	// One request, one operation: the first marked call has it.
	slot := opdriver.SlotFrom(ctx)
	if _, filled := slot.Operation(); filled {
		return nil
	}

	start, ok := s.describe(ctx)
	if !ok {
		return nil
	}

	start.Kind = cmp.Or(start.Kind, c.OpKind)

	// Nobody could ask for the record, and it would push out one a client polls.
	if opdriver.Nested(ctx) && !opdriver.Listed(start.Kind) {
		return nil
	}

	op, err := s.rec.Record(start)
	if err != nil {
		// The provider's change is made: the caller gets its result.
		slog.ErrorContext(ctx, "operation not recorded", "cloud", c.Cloud, "service", c.Service, "operation", c.Operation, "error", err)

		return nil
	}

	slot.Fill(op)

	return nil
}

// Call0Op is Call0 for a method marked //cloudemu:operation: after the
// provider ran, describe says which operation the chain records.
func Call0Op(ctx context.Context, c *Chain, op config.Op, args func() map[string]any, fn func(context.Context),
	describe func(context.Context) (opdriver.Start, bool),
) {
	if c.Records() {
		c = c.recording(describe)
	}

	Call0(ctx, c, op, args, fn)
}

// CallEOp is CallE for a method marked //cloudemu:operation: after the
// provider returned success, describe says which operation the chain records.
func CallEOp(ctx context.Context, c *Chain, op config.Op, args func() map[string]any, fn func(context.Context) error,
	describe func(context.Context) (opdriver.Start, bool),
) error {
	if c.Records() {
		c = c.recording(describe)
	}

	return CallE(ctx, c, op, args, fn)
}

// Call1Op is Call1 for a method marked //cloudemu:operation. describe also
// gets the value the provider returned.
func Call1Op[T any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) (T, error), describe func(context.Context, T) (opdriver.Start, bool),
) (T, error) {
	if !c.Records() {
		return Call1(ctx, c, op, args, fn)
	}

	var out T

	return Call1(ctx, c.recording(func(ctx context.Context) (opdriver.Start, bool) { return describe(ctx, out) }), op, args,
		func(ctx context.Context) (T, error) {
			var err error

			out, err = fn(ctx)

			return out, err
		})
}

// Call1NOp is Call1N for a method marked //cloudemu:operation. describe also
// gets the value the provider returned.
func Call1NOp[T any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) T, describe func(context.Context, T) (opdriver.Start, bool),
) T {
	if !c.Records() {
		return Call1N(ctx, c, op, args, fn)
	}

	var out T

	return Call1N(ctx, c.recording(func(ctx context.Context) (opdriver.Start, bool) { return describe(ctx, out) }), op, args,
		func(ctx context.Context) T {
			out = fn(ctx)

			return out
		})
}

// Call2Op is Call2 for a method marked //cloudemu:operation. describe also
// gets the values the provider returned.
func Call2Op[T, U any](ctx context.Context, c *Chain, op config.Op, args func() map[string]any,
	fn func(context.Context) (T, U, error), describe func(context.Context, T, U) (opdriver.Start, bool),
) (t T, u U, err error) {
	if !c.Records() {
		return Call2(ctx, c, op, args, fn)
	}

	var (
		rt T
		ru U
	)

	return Call2(ctx, c.recording(func(ctx context.Context) (opdriver.Start, bool) { return describe(ctx, rt, ru) }), op, args,
		func(ctx context.Context) (T, U, error) {
			var perr error

			rt, ru, perr = fn(ctx)

			return rt, ru, perr
		})
}
