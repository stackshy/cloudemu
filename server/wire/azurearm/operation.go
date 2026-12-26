package azurearm

import (
	"context"
	"time"
)

type operationStartKey struct{}

// WithOperationStart returns ctx carrying the time an asynchronous operation
// was issued, so the handler that answers its status poll can report when it
// started instead of inventing a timestamp.
func WithOperationStart(ctx context.Context, start time.Time) context.Context {
	return context.WithValue(ctx, operationStartKey{}, start)
}

// OperationStart returns the issue time of the operation a poll request asks
// about. ok is false when the poll did not go through the operation registry.
func OperationStart(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(operationStartKey{}).(time.Time)

	return t, ok
}
