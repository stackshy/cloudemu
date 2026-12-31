package config

import (
	"context"
	"time"
)

// Stage places an interceptor in the chain. The chain sorts interceptors
// stably by stage, so the order a caller passes them in does not matter.
type Stage int

const (
	// StageObserve is outermost and sees every result, injected errors
	// included: recorder, metrics, and interceptors that declare no stage.
	StageObserve Stage = iota
	// StageLatency delays a call.
	StageLatency
	// StageLimit throttles, once per request.
	StageLimit
	// StageFault fails calls: chaos, then inject.
	StageFault
	// StageOperation is innermost, around the provider alone: it records the
	// long-running operation of a call that succeeded.
	StageOperation
)

// Op names one driver call. Service is the capability label from
// docs/coverage and Native the provider package or per-field label, so a
// filter can match either.
type Op struct {
	Service, Native, Operation string
	// CanFail is false for a method with no error result: interceptors may
	// observe it but cannot fail it.
	CanFail bool
	// OpKind is the kind of operation the provider's //cloudemu:operation
	// marker gives a long-running method, empty for any other.
	OpKind string
}

// Call is one driver call as an interceptor sees it.
type Call struct {
	Op
	Cloud string    // aws, azure, gcp, oci, openshift, kubernetes
	Start time.Time // from the provider's Clock
	// Args builds the call's arguments by name. It is built at most once,
	// and only when an interceptor calls it.
	Args func() map[string]any
	// Result is what the provider returned: the value for one result, a
	// []any for several, nil for none or when the chain stopped first.
	Result any
	// Err is the error returned by the inner part of the chain.
	Err error
}

// Matches reports whether the call carries the given labels. An empty label
// matches any call.
func (c *Call) Matches(cloud, service, native, operation string) bool {
	return (cloud == "" || cloud == c.Cloud) &&
		(service == "" || service == c.Service) &&
		(native == "" || native == c.Native) &&
		(operation == "" || operation == c.Operation)
}

// Interceptor wraps a driver call. It calls next to continue the chain, or
// returns without calling it to answer for the provider.
type Interceptor interface {
	Intercept(ctx context.Context, c *Call, next func(context.Context) error) error
}

// Staged is implemented by an interceptor that belongs in a stage other
// than StageObserve.
type Staged interface{ Stage() Stage }

// WithInterceptors adds interceptors to every driver call of the provider.
// Calls accumulate.
func WithInterceptors(list ...Interceptor) Option {
	return func(o *Options) {
		o.Interceptors = append(o.Interceptors, list...)
	}
}
