package cache

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// actionDepth is the depth of an action on a cache: {name}/{action}.
const actionDepth = 2

// rebootRequest is the body of Redis.ForceReboot. Ports is accepted and unused.
type rebootRequest struct {
	RebootType string `json:"rebootType"`
	ShardID    *int   `json:"shardId"`
}

type rebootResponse struct {
	Message string `json:"message"`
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
