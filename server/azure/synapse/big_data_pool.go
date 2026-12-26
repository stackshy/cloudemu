package synapse

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func (h *Handler) serveBigDataPool(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if onlyGet(w, r) {
			list, err := h.synapse.ListBigDataPools(r.Context(), workspaceRef(rp))
			writeList(w, list, err, toBigDataPoolResponse)
		}

		return
	}

	serveChildItem(w, r, rp, h.putBigDataPool, h.synapse.GetBigDataPool, h.synapse.DeleteBigDataPool, toBigDataPoolResponse)
}

// putBigDataPool serves the Spark-pool create/update LRO. The armsynapse
// BigDataPoolsClient.BeginCreateOrUpdate poller accepts a synchronous 200 (or
// 202), not 201.
func (h *Handler) putBigDataPool(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req bigDataPoolRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	pool, err := h.synapse.CreateOrUpdateBigDataPool(r.Context(), workspaceRef(rp), rp.SubResourceName, &driver.BigDataPoolInput{
		Location: req.Location,
		Tags:     req.Tags,
		Settings: driver.BigDataPoolSettings{
			NodeCount:      req.Properties.NodeCount,
			NodeSize:       req.Properties.NodeSize,
			NodeSizeFamily: req.Properties.NodeSizeFamily,
			AutoScale:      (*driver.AutoScale)(req.Properties.AutoScale),
			AutoPause:      (*driver.AutoPause)(req.Properties.AutoPause),
			SparkVersion:   req.Properties.SparkVersion,
		},
	})
	writeResource(w, http.StatusOK, pool, err, toBigDataPoolResponse)
}

func toBigDataPoolResponse(pool *driver.BigDataPool) bigDataPoolResponse {
	return bigDataPoolResponse{
		ID:       pool.ID,
		Name:     pool.Name,
		Type:     armTypeBigDataPool,
		Location: pool.Location,
		Tags:     pool.Tags,
		Properties: bigDataPoolRespProps{
			ProvisioningState: pool.ProvisioningState,
			NodeCount:         pool.Settings.NodeCount,
			NodeSize:          pool.Settings.NodeSize,
			NodeSizeFamily:    pool.Settings.NodeSizeFamily,
			AutoScale:         (*autoScale)(pool.Settings.AutoScale),
			AutoPause:         (*autoPause)(pool.Settings.AutoPause),
			SparkVersion:      pool.Settings.SparkVersion,
		},
	}
}
