package cache

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// requestScope is the resource scope carried by the request path.
func requestScope(rp *azurearm.ResourcePath) scope.Scope {
	return scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}
}

// redis returns the ARM view of the backend, or writes that it has none.
func (h *Handler) redis(w http.ResponseWriter) (cachedriver.RedisInstances, bool) {
	redis, ok := h.cache.(cachedriver.RedisInstances)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "resource groups are not supported by this backend"))
	}

	return redis, ok
}

// createOrUpdateCache handles PUT (Redis.BeginCreate) and PATCH (Redis.Update).
// Only a PUT creates the cache; when another resource group has the name, the
// create answers 409.
func (h *Handler) createOrUpdateCache(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body redisJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	redis, ok := h.redis(w)
	if !ok {
		return
	}

	info, err := redis.UpdateCacheInScope(r.Context(), cacheConfigFromBody(rp, &body))
	if cerrors.IsNotFound(err) && r.Method != http.MethodPatch {
		h.createNewCache(w, r, rp, &body)
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	resp := toRedisJSON(rp, info)
	attachAccessKeys(&resp, info)
	azurearm.WriteJSON(w, http.StatusOK, resp)
}

// createNewCache provisions a cache under the request's resource-group scope.
// If the name is already taken (globally, by another scope), CreateCache's own
// AlreadyExists check fires and maps to 409 Conflict.
func (h *Handler) createNewCache(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, body *redisJSON) {
	info, err := h.cache.CreateCache(r.Context(), cacheConfigFromBody(rp, body))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	resp := toRedisJSON(rp, info)
	attachAccessKeys(&resp, info)
	azurearm.WriteJSON(w, http.StatusCreated, resp)
}

// cacheConfigFromBody builds the driver config shared by create and update.
func cacheConfigFromBody(rp *azurearm.ResourcePath, body *redisJSON) cachedriver.CacheConfig {
	cfg := cachedriver.CacheConfig{
		Name:     rp.ResourceName,
		Engine:   "redis",
		Location: body.Location,
		Tags:     body.Tags,
		Zones:    body.Zones,
		Identity: body.Identity,
		Scope:    requestScope(rp),
	}
	applySKUAndClustering(&cfg, body)
	applyRedisProperties(&cfg, body)

	return cfg
}

// attachAccessKeys adds the cache's access keys to a Create/Update response.
// Real Azure returns properties.accessKeys only on create/update (never on
// Get/List), so Get and List keep using the bare toRedisJSON.
func attachAccessKeys(out *redisJSON, info *cachedriver.CacheInfo) {
	if info.PrimaryKey == "" && info.SecondaryKey == "" {
		return
	}

	out.Properties.AccessKeys = &accessKeysJSON{
		PrimaryKey:   info.PrimaryKey,
		SecondaryKey: info.SecondaryKey,
	}
}

// applySKUAndClustering copies the request's SKU family/capacity and the
// Premium clustering fields (shardCount, replicasPerPrimary; replicasPerMaster
// is accepted as the legacy alias) onto the driver config, so a clustered
// Premium cache round-trips instead of collapsing to a stub SKU.
func applySKUAndClustering(cfg *cachedriver.CacheConfig, body *redisJSON) {
	if body.Properties == nil {
		return
	}

	if sku := body.Properties.SKU; sku != nil {
		cfg.SKUName = sku.Name
		cfg.SKUFamily = sku.Family
		cfg.SKUCapacity = sku.Capacity
	}

	cfg.ShardCount = body.Properties.ShardCount

	cfg.ReplicasPerPrimary = body.Properties.ReplicasPerPrimary
	if cfg.ReplicasPerPrimary == 0 {
		cfg.ReplicasPerPrimary = body.Properties.ReplicasPerMaster
	}
}

// applyRedisProperties copies the remaining top-level Redis properties
// (redisConfiguration, enableNonSslPort, minimumTlsVersion, publicNetworkAccess,
// redisVersion) from the request onto the driver config so they round-trip
// instead of being dropped. Absent fields stay zero/nil, which the driver's
// UpdateCache treats as "leave unchanged" so a partial PATCH does not wipe them.
func applyRedisProperties(cfg *cachedriver.CacheConfig, body *redisJSON) {
	if body.Properties == nil {
		return
	}

	cfg.RedisConfiguration = body.Properties.RedisConfiguration
	cfg.EnableNonSSLPort = body.Properties.EnableNonSSLPort
	cfg.MinimumTLSVersion = body.Properties.MinimumTLSVersion
	cfg.PublicNetworkAccess = body.Properties.PublicNetworkAccess
	cfg.RedisVersion = body.Properties.RedisVersion
}

// getCache handles GET on a single resource (Redis.Get).
func (h *Handler) getCache(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if info, ok := h.cacheInScope(w, r, rp); ok {
		azurearm.WriteJSON(w, http.StatusOK, toRedisJSON(rp, info))
	}
}

// listKeys handles POST .../redis/{name}/listKeys (Redis.ListKeys). Returns the
// cache's primary and secondary access keys.
func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	keys, ok := h.cache.(cachedriver.AccessKeys)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidAction,
			"access keys are not supported by this backend"))
		return
	}

	if _, ok := h.cacheInScope(w, r, rp); !ok {
		return
	}

	primary, secondary, err := keys.ListCacheKeys(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, accessKeysJSON{PrimaryKey: primary, SecondaryKey: secondary})
}

// regenerateKey handles POST .../redis/{name}/regenerateKey (Redis.RegenerateKey).
// The body selects which key to rotate ("Primary" or "Secondary"); the response
// carries both current keys.
func (h *Handler) regenerateKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	redis, ok := h.redis(w)
	if !ok {
		return
	}

	keys, ok := h.cache.(cachedriver.AccessKeys)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "access keys are not supported by this cache driver"))
		return
	}

	var body regenerateKeyRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if err := redis.CheckKeyRequest(r.Context(), rp.ResourceName, requestScope(rp), body.KeyType); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	primary, secondary, err := keys.RegenerateCacheKey(r.Context(), rp.ResourceName, body.KeyType)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, accessKeysJSON{PrimaryKey: primary, SecondaryKey: secondary})
}

// cacheInScope returns the cache of the request's resource group, or writes why
// there is none.
func (h *Handler) cacheInScope(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) (*cachedriver.CacheInfo, bool) {
	redis, ok := h.redis(w)
	if !ok {
		return nil, false
	}

	info, err := redis.GetCacheInScope(r.Context(), rp.ResourceName, requestScope(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return nil, false
	}

	return info, true
}

// deleteCache handles DELETE (Redis.BeginDelete). Returning 200/204 completes
// the SDK's poller on the first response.
//
// A cache found by name but recorded under a DIFFERENT resource group than the
// request path is, from this scope's perspective, not here: real ARM resource
// IDs are scoped by subscription+resourceGroup, so a DELETE naming the wrong
// group must not touch the resource that actually lives elsewhere; it is a
// no-op success, exactly like deleting a name that never existed.
func (h *Handler) deleteCache(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	redis, ok := h.redis(w)
	if !ok {
		return
	}

	_, err := redis.GetCacheInScope(r.Context(), rp.ResourceName, requestScope(rp))
	if err == nil {
		err = h.cache.DeleteCache(r.Context(), rp.ResourceName)
	}

	writeDeleteStatus(w, err)
}

// writeDeleteStatus maps a delete result to the ARM idempotent-DELETE
// contract: success is 200, "already gone" (NotFound) is 204 No Content
// rather than an error, the same convention every other Azure handler in
// this codebase follows (acr, aks, containerapps, cosmosaccount, cosmosdb,
// databricks, dns, eventgrid, eventhub, kusto, loganalytics, managedidentity).
func writeDeleteStatus(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case cerrors.IsNotFound(err):
		w.WriteHeader(http.StatusNoContent)
	default:
		azurearm.WriteCErr(w, err)
	}
}

// listCaches handles GET on the collection (Redis.ListByResourceGroup /
// ListBySubscription). The filter carries the path's subscription and, for
// RG-level lists, its resource group; subscription-level lists leave the
// resource group empty so the filter spans the subscription's groups.
func (h *Handler) listCaches(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	infos, err := h.cache.ListCaches(r.Context(),
		scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]redisJSON, 0, len(infos))
	for i := range infos {
		out = append(out, toRedisJSON(rp, &infos[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, redisListResult{Value: out})
}

// forceReboot handles POST .../redis/{name}/forceReboot (Redis.ForceReboot).
func (h *Handler) forceReboot(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	redis, ok := h.redis(w)
	if !ok {
		return
	}

	var body rebootRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	err := redis.ForceRebootCache(r.Context(), rp.ResourceName, requestScope(rp), body.RebootType, body.ShardID)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, rebootResponse{Message: "The reboot of the cache has started."})
}
