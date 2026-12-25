// Package badarity returns three values and no error.
package badarity

import "context"

type Mock struct{}

func (m *Mock) Triple(ctx context.Context) (string, string, string) { return "", "", "" }
