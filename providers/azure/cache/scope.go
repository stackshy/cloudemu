package cache

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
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

// ReplaceCacheInScope replaces the cache with cfg when it lives in the resource
// group of cfg.Scope. A PUT carries the whole desired state (ARM create or
// replace), so a setting the request omits goes back to its create-time default
// instead of keeping the stored one; a PATCH keeps merging through
// UpdateCacheInScope. A cache's location is set at create and never changes.
//
// The resource group and the location are checked inside the same store write
// that applies the replace, so a delete and create of the same name cannot slip
// between the check and the write.
//
//nolint:gocritic // cfg by value, as in UpdateCache
func (m *Mock) ReplaceCacheInScope(ctx context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	if err := checkClustering(&cfg); err != nil {
		return nil, err
	}

	var result driver.CacheInfo

	found, err := m.caches.Mutate(cfg.Name, func(cdp **cacheData) error {
		cd := *cdp

		// A new record is swapped in, never the shared one edited in place, as in
		// UpdateCache: GetCache snapshots cd.info without a lock. An older snapshot
		// can hold no location at all, and GetCache reports the default for it, so
		// the defaults are filled in before the location is compared.
		updated := *cd
		updated.info = withDefaults(updated.info)

		if !inResourceGroup(&updated.info, cfg.Scope) {
			return notInResourceGroup(cfg.Name, cfg.Scope)
		}

		if cfg.Location != "" &&
			subdriver.NormalizeLocation(cfg.Location) != subdriver.NormalizeLocation(updated.info.Location) {
			return errors.NewReason(errors.InvalidArgument, "InvalidParameterValue", "location can only be set at create")
		}

		replaceCacheConfig(&updated.info, &cfg)
		result = cloneCacheInfo(&updated.info)
		*cdp = &updated

		return nil
	})
	if !found {
		return nil, notInResourceGroup(cfg.Name, cfg.Scope)
	}

	if err != nil {
		return nil, err
	}

	return &result, nil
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
