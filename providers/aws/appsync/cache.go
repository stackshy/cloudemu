package appsync

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const (
	cacheTTLMin = 1
	cacheTTLMax = 3600
)

//nolint:gochecknoglobals // immutable enum sets, read-only after init.
var (
	validCacheTypes = setOf("T2_SMALL", "T2_MEDIUM", "R4_LARGE", "R4_XLARGE", "R4_2XLARGE", "R4_4XLARGE", "R4_8XLARGE",
		"SMALL", "MEDIUM", "LARGE", "XLARGE", "LARGE_2X", "LARGE_4X", "LARGE_8X", "LARGE_12X")
	validCacheBehaviors = setOf("FULL_REQUEST_CACHING", "PER_RESOLVER_CACHING", "OPERATION_LEVEL_CACHING")
	validCacheMetrics   = setOf("ENABLED", "DISABLED")
)

func setOf(vals ...string) map[string]bool {
	out := make(map[string]bool, len(vals))
	for _, v := range vals {
		out[v] = true
	}

	return out
}

// observeCache returns the cache as clients see it now, reaping a cache whose
// DELETING window has elapsed.
func (m *Mock) observeCache(ad *apiData, apiID string) *driver.APICache {
	if ad.cache == nil {
		return nil
	}

	now := m.now()
	if ad.cache.Status == driver.CacheDeleting && m.cacheSettle.Settled(apiID, now) {
		ad.cache = nil

		m.cacheSettle.Clear(apiID)

		return nil
	}

	out := *ad.cache
	out.Status = m.cacheSettle.State(apiID, now, ad.cache.Status)

	return &out
}

// CreateAPICache creates the API's cache; one cache per API.
func (m *Mock) CreateAPICache(_ context.Context, in *driver.APICacheInput) (*driver.APICache, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil {
		return nil, err
	}

	var out *driver.APICache

	err = m.editAPI(ad, func(ad *apiData) error {
		if m.observeCache(ad, in.APIID) != nil {
			return badRequest("the GraphQL API %s already has an API cache", in.APIID)
		}

		if verr := checkCache(in, true); verr != nil {
			return verr
		}

		c := cacheFromInput(in)
		c.Status = driver.CacheAvailable
		ad.cache = &c

		m.cacheSettle.Begin(in.APIID, driver.CacheCreating, m.now(), m.opts.SettleDuration(settle.DefaultCacheSettle))

		out = m.cacheView(ad, in.APIID)

		return nil
	})

	return out, err
}

// GetAPICache returns the API's cache.
func (m *Mock) GetAPICache(_ context.Context, apiID string) (*driver.APICache, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var out *driver.APICache

	// The edit stores a lazily reaped cache too.
	err = m.editAPI(ad, func(ad *apiData) error {
		out = m.observeCache(ad, apiID)

		return nil
	})
	if err != nil {
		return nil, err
	}

	if out == nil {
		return nil, notFound("The API cache for GraphQL API %s was not found", apiID)
	}

	return out, nil
}

// UpdateAPICache changes the cache's ttl, behavior and (optionally) type.
func (m *Mock) UpdateAPICache(_ context.Context, in *driver.APICacheInput) (*driver.APICache, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil {
		return nil, err
	}

	var out *driver.APICache

	err = m.editAPI(ad, func(ad *apiData) error {
		cur := m.observeCache(ad, in.APIID)
		if cur == nil {
			return notFound("The API cache for GraphQL API %s was not found", in.APIID)
		}

		if cur.Status != driver.CacheAvailable {
			return concurrentModification("The API cache is %s", cur.Status)
		}

		if verr := checkCache(in, false); verr != nil {
			return verr
		}

		ad.cache.TTL = in.TTL
		ad.cache.APICachingBehavior = in.APICachingBehavior

		if in.Type != "" {
			ad.cache.Type = in.Type
		}

		if in.HealthMetricsConfig != "" {
			ad.cache.HealthMetricsConfig = in.HealthMetricsConfig
		}

		m.cacheSettle.Begin(in.APIID, driver.CacheModifying, m.now(), m.opts.SettleDuration(settle.DefaultCacheModifySettle))

		out = m.cacheView(ad, in.APIID)

		return nil
	})

	return out, err
}

// DeleteAPICache removes the cache, passing through DELETING under AsyncSettle.
func (m *Mock) DeleteAPICache(_ context.Context, apiID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		cur := m.observeCache(ad, apiID)
		if cur == nil {
			return notFound("The API cache for GraphQL API %s was not found", apiID)
		}

		if cur.Status != driver.CacheAvailable {
			return concurrentModification("The API cache is %s", cur.Status)
		}

		d := m.opts.SettleDuration(settle.DefaultCacheSettle)
		if d <= 0 {
			ad.cache = nil

			m.cacheSettle.Clear(apiID)

			return nil
		}

		ad.cache.Status = driver.CacheDeleting
		m.cacheSettle.Begin(apiID, driver.CacheDeleting, m.now(), d)

		return nil
	})
}

// FlushAPICache empties the cache; it must be AVAILABLE.
func (m *Mock) FlushAPICache(_ context.Context, apiID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		cur := m.observeCache(ad, apiID)
		if cur == nil {
			return notFound("The API cache for GraphQL API %s was not found", apiID)
		}

		if cur.Status != driver.CacheAvailable {
			return concurrentModification("The API cache is %s", cur.Status)
		}

		return nil
	})
}

func (m *Mock) cacheView(ad *apiData, apiID string) *driver.APICache {
	return m.observeCache(ad, apiID)
}

func cacheFromInput(in *driver.APICacheInput) driver.APICache {
	return driver.APICache{
		APIID: in.APIID, Type: in.Type, TTL: in.TTL, APICachingBehavior: in.APICachingBehavior,
		TransitEncryptionEnabled: in.TransitEncryptionEnabled, AtRestEncryptionEnabled: in.AtRestEncryptionEnabled,
		HealthMetricsConfig: defaultString(in.HealthMetricsConfig, "DISABLED"),
	}
}

func checkCache(in *driver.APICacheInput, create bool) error {
	if in.Type == "" && create {
		return badRequest("type is required")
	}

	if in.Type != "" && !validCacheTypes[in.Type] {
		return badRequest("1 validation error detected: Value '%s' at 'type' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [T2_SMALL, T2_MEDIUM, R4_LARGE, R4_XLARGE, R4_2XLARGE, R4_4XLARGE, "+
			"R4_8XLARGE, SMALL, MEDIUM, LARGE, XLARGE, LARGE_2X, LARGE_4X, LARGE_8X, LARGE_12X]", in.Type)
	}

	if !validCacheBehaviors[in.APICachingBehavior] {
		return badRequest("1 validation error detected: Value '%s' at 'apiCachingBehavior' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [FULL_REQUEST_CACHING, PER_RESOLVER_CACHING, OPERATION_LEVEL_CACHING]",
			in.APICachingBehavior)
	}

	if in.TTL < cacheTTLMin || in.TTL > cacheTTLMax {
		return badRequest("ttl must be between %d and %d seconds", cacheTTLMin, cacheTTLMax)
	}

	if in.HealthMetricsConfig != "" && !validCacheMetrics[in.HealthMetricsConfig] {
		return badRequest("healthMetricsConfig must be ENABLED or DISABLED")
	}

	return nil
}
