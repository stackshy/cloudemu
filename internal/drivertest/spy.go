package drivertest

import (
	"context"
	"slices"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
)

// Spy is an interceptor that keeps the operations it sees and fails those a
// test names.
type Spy struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]error
}

// Intercept implements config.Interceptor.
func (s *Spy) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	s.mu.Lock()
	s.calls = append(s.calls, c.Operation)
	err := s.fail[c.Operation]
	s.mu.Unlock()

	if err != nil {
		return err
	}

	return next(ctx)
}

// Fail makes every later call of operation return err; nil lets it pass again.
func (s *Spy) Fail(operation string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fail == nil {
		s.fail = map[string]error{}
	}

	s.fail[operation] = err
}

// Take returns the operations seen since the last Take, in order.
func (s *Spy) Take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := slices.Clone(s.calls)
	s.calls = nil

	return out
}
