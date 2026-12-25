package mock

import (
	stdctx "context"

	"example.com/fakectx"
)

// Pair returns two values and an error.
func (m *Mock) Pair(ctx stdctx.Context, n int) (a, b string, err error) { return "", "", nil }

// NotCtx takes a Context type that is not context.Context.
func (m *Mock) NotCtx(ctx fakectx.Context) error { return nil }
