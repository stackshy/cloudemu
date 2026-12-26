// Package ratelimit limits how many requests a provider accepts per second,
// with a token bucket.
//
//	limit := ratelimit.New(100, 10, config.RealClock{}) // 100 requests a second, burst 10
//	cloud := cloudemu.NewAWS(config.WithInterceptors(limit))
package ratelimit

import (
	"context"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
)

// Limiter is a token bucket rate limiter. It is a config.Interceptor: pass it
// to a provider with config.WithInterceptors. Providers that share a limiter
// share its tokens.
type Limiter struct {
	mu         sync.Mutex
	rate       float64 // tokens per second
	burst      int     // max tokens
	tokens     float64
	lastRefill time.Time
	clock      config.Clock
}

// New returns a limiter that allows rate requests per second and bursts of up
// to burst. The bucket refills on clock, so pass the provider's clock. clock is
// required; New panics without one.
func New(rate float64, burst int, clock config.Clock) *Limiter {
	if clock == nil {
		panic("ratelimit: New needs a clock, such as config.RealClock{}")
	}

	return &Limiter{
		rate:       rate,
		burst:      burst,
		tokens:     float64(burst),
		lastRefill: clock.Now(),
		clock:      clock,
	}
}

// Stage places the limiter outside chaos and injection, so a throttled call
// never reaches them, and inside recorders and metrics, which see it fail.
func (*Limiter) Stage() config.Stage { return config.StageLimit }

// Intercept takes one token per request, however many driver calls the request
// makes, and fails every call of a request that gets none. A method with no
// error result cannot be refused, so it takes no token.
func (l *Limiter) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if !c.CanFail {
		return next(ctx)
	}

	if err := intercept.PerRequest(ctx, l, l.Allow); err != nil {
		return err
	}

	return next(ctx)
}

// Allow checks if a request is allowed. Returns a Throttled error if rate limited.
func (l *Limiter) Allow() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.Now()
	elapsed := now.Sub(l.lastRefill).Seconds()

	l.tokens += elapsed * l.rate
	if l.tokens > float64(l.burst) {
		l.tokens = float64(l.burst)
	}

	l.lastRefill = now

	if l.tokens < 1 {
		return cerrors.New(cerrors.Throttled, "rate limit exceeded")
	}

	l.tokens--

	return nil
}
