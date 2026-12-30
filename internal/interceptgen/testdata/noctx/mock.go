// Package noctx has a driver method without a context, so the chain would
// miss its calls.
package noctx

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

type Mock struct{}

func (m *Mock) DeleteFunction(ctx context.Context, name string) error { return nil }

func (m *Mock) RegisterHandler(name string, handler driver.HandlerFunc) {}

// SetClock is wiring: no driver interface has it.
func (m *Mock) SetClock(now func() int64) {}
