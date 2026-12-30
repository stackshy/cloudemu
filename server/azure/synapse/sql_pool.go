package synapse

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func (h *Handler) serveSQLPool(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if s, ok := findSQLPoolSetting(rp); ok {
		h.serveSQLPoolSetting(w, r, rp, &s)
		return
	}

	switch {
	case rp.SubResourceName == "":
		if onlyGet(w, r) {
			list, err := h.synapse.ListSQLPools(r.Context(), workspaceRef(rp))
			writeList(w, list, err, toSQLPoolResponse)
		}
	case rp.SubResourceAction != "":
		h.sqlPoolAction(w, r, rp)
	default:
		serveChildItem(w, r, rp, h.writeSQLPool, h.synapse.GetSQLPool, h.synapse.DeleteSQLPool, toSQLPoolResponse)
	}
}

// writeSQLPool serves the SQL-pool create/replace LRO (PUT) and the partial
// update LRO (PATCH), which never creates a pool. Both answer with a
// synchronous 200: the armsynapse SQLPoolsClient.BeginCreate poller fails its
// initial-response status check on a 201.
func (h *Handler) writeSQLPool(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req sqlPoolRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	write := h.synapse.CreateOrUpdateSQLPool
	if r.Method == http.MethodPatch {
		write = h.synapse.UpdateSQLPool
	}

	pool, err := write(r.Context(), workspaceRef(rp), rp.SubResourceName, &driver.SQLPoolInput{
		Location:           req.Location,
		Tags:               req.Tags,
		SKU:                (*driver.SKU)(req.SKU),
		Collation:          req.Properties.Collation,
		MaxSizeBytes:       req.Properties.MaxSizeBytes,
		CreateMode:         req.Properties.CreateMode,
		StorageAccountType: req.Properties.StorageAccountType,
	})
	writeResource(w, http.StatusOK, pool, err, toSQLPoolResponse)
}

// sqlPoolAction serves pause and resume. The synchronous 200 body makes the
// armsynapse BeginPause/BeginResume poller finalize on its first poll.
func (h *Handler) sqlPoolAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	var (
		pool *driver.SQLPool
		err  error
	)

	switch strings.ToLower(rp.SubResourceAction) {
	case actionPause:
		pool, err = h.synapse.PauseSQLPool(r.Context(), workspaceRef(rp), rp.SubResourceName)
	case actionResume:
		pool, err = h.synapse.ResumeSQLPool(r.Context(), workspaceRef(rp), rp.SubResourceName)
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported SQL pool action"))
		return
	}

	writeResource(w, http.StatusOK, pool, err, toSQLPoolResponse)
}

func toSQLPoolResponse(pool *driver.SQLPool) sqlPoolResponse {
	return sqlPoolResponse{
		ID:       pool.ID,
		Name:     pool.Name,
		Type:     armTypeSQLPool,
		Location: pool.Location,
		Tags:     pool.Tags,
		SKU:      (*sku)(pool.SKU),
		Properties: sqlPoolRespProps{
			ProvisioningState:  pool.ProvisioningState,
			Status:             pool.Status,
			Collation:          pool.Collation,
			MaxSizeBytes:       pool.MaxSizeBytes,
			CreateMode:         pool.CreateMode,
			StorageAccountType: pool.StorageAccountType,
		},
	}
}
