package cache

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.RedisInstances = (*Mock)(nil)

func inResourceGroup(info *driver.CacheInfo, in scope.Scope) bool {
	return info.Scope.Matches(scope.Scope{Subscription: in.Subscription, ResourceGroup: in.ResourceGroup})
}

func notInResourceGroup(name string, in scope.Scope) error {
	return errors.Newf(errors.NotFound, "cache %s not found in resource group %s", name, in.ResourceGroup)
}

// GetCacheInScope returns the cache when it lives in the resource group of in.
func (m *Mock) GetCacheInScope(ctx context.Context, name string, in scope.Scope) (*driver.CacheInfo, error) {
	info, err := m.GetCache(ctx, name)
	if err != nil {
		return nil, err
	}

	if !inResourceGroup(info, in) {
		return nil, notInResourceGroup(name, in)
	}

	return info, nil
}

// ParentCache returns the cache a child request names.
func (m *Mock) ParentCache(ctx context.Context, name string, in scope.Scope) (*driver.CacheInfo, error) {
	info, err := m.GetCacheInScope(ctx, name, in)
	if errors.IsNotFound(err) {
		return nil, errors.NewReasonf(errors.NotFound, "ParentResourceNotFound",
			"Can not perform requested operation on nested resource. Parent resource '%s' not found.", name)
	}

	return info, err
}

// UpdateCacheInScope updates the cache when it lives in the resource group of
// cfg.Scope.
//
//nolint:gocritic // cfg by value, as in UpdateCache
func (m *Mock) UpdateCacheInScope(ctx context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	if err := checkClustering(&cfg); err != nil {
		return nil, err
	}

	if info, err := m.GetCache(ctx, cfg.Name); err != nil || !inResourceGroup(info, cfg.Scope) {
		return nil, notInResourceGroup(cfg.Name, cfg.Scope)
	}

	return m.UpdateCache(ctx, cfg)
}

// CheckKeyRequest judges the rotation of a key of a cache of the resource group
// of in.
//
//cloudemu:nointercept RegenerateCacheKey is the operation
func (m *Mock) CheckKeyRequest(ctx context.Context, name string, in scope.Scope, keyType string) error {
	if err := checkKeyType(keyType); err != nil {
		return err
	}

	_, err := m.GetCacheInScope(ctx, name, in)

	return err
}
