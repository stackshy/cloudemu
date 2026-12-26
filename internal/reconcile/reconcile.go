// Package reconcile runs the work a restored provider does on a real engine.
package reconcile

import (
	"errors"
	"fmt"
)

// Each calls fn for every key and returns the failures together, each with
// kind and its key. It does not stop at the first one: a resource that cannot
// be started must not keep the others down.
func Each(kind string, keys []string, fn func(key string) error) error {
	var errs []error

	for _, key := range keys {
		if err := fn(key); err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", kind, key, err))
		}
	}

	return errors.Join(errs...)
}
