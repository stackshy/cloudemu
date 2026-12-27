package driver

// ComputeUnwrapper is implemented by a driver that wraps another one, such as the
// chaos wrapper, so the optional capabilities of the inner driver stay reachable
// through it.
type ComputeUnwrapper interface {
	UnwrapCompute() Compute
}

// ComputeAs returns c, or the first driver it wraps, as a T. A call on a wrapped
// driver's T bypasses the wrapper, injected faults included, so use it for rules,
// catalogs and lookups, not for an operation the wrapper is meant to intercept.
func ComputeAs[T any](c Compute) (T, bool) {
	for c != nil {
		if t, ok := c.(T); ok {
			return t, true
		}

		u, ok := c.(ComputeUnwrapper)
		if !ok {
			break
		}

		c = u.UnwrapCompute()
	}

	var zero T

	return zero, false
}
