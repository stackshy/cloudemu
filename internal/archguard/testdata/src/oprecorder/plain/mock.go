// Package plain is a mock without a long-running method.
package plain

import (
	"context"

	"github.com/stackshy/cloudemu/v2/features/intercept"
)

// Mock is the provider.
type Mock struct{}

// Create answers at once.
func (*Mock) Create(context.Context) error { return nil }

// API is the intercepted Mock.
type API struct{ *Mock }

// NewAPI wraps m.
func NewAPI(m *Mock, _ *intercept.Chain, _ string) *API { return &API{Mock: m} }
