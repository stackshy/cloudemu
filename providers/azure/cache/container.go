package cache

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a cache in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.caches, in, "Microsoft.Cache", "redis", func(v *cacheData) (scope.Scope, string) {
		return v.info.Scope, v.info.Name
	}), nil
}

// scopeOf is the subscription and resource group of the cache name.
func (m *Mock) scopeOf(name string) scope.Scope {
	if cd, ok := m.caches.Get(cacheKey(name)); ok {
		return cd.info.Scope
	}

	return scope.Scope{}
}
