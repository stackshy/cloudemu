package kusto

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func (h *Handler) serveDatabase(w http.ResponseWriter, r *http.Request, kp kustoPath, dbName string) {
	switch r.Method {
	case http.MethodPut:
		h.createDatabase(w, r, kp, dbName)
	case http.MethodPatch:
		h.updateDatabase(w, r, kp, dbName)
	case http.MethodGet:
		h.getDatabase(w, r, kp, dbName)
	case http.MethodDelete:
		existed, err := h.kusto.DeleteDatabase(r.Context(), kp.ref(), dbName)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// createDatabase serves the database PUT. As for a cluster, the SDK's poller
// ends on this response.
func (h *Handler) createDatabase(w http.ResponseWriter, r *http.Request, kp kustoPath, dbName string) {
	var req databaseRequest
	if !decodeBody(w, r, &req) {
		return
	}

	db, isNew, err := h.kusto.CreateOrUpdateDatabase(r.Context(), kp.ref(), dbName, req.input())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, created(isNew), toDatabaseResource(db))
}

// updateDatabase serves the database PATCH.
func (h *Handler) updateDatabase(w http.ResponseWriter, r *http.Request, kp kustoPath, dbName string) {
	var req databaseRequest
	if !decodeBody(w, r, &req) {
		return
	}

	db, err := h.kusto.UpdateDatabase(r.Context(), kp.ref(), dbName, req.input())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toDatabaseResource(db))
}

func (h *Handler) getDatabase(w http.ResponseWriter, r *http.Request, kp kustoPath, dbName string) {
	db, err := h.kusto.GetDatabase(r.Context(), kp.ref(), dbName)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toDatabaseResource(db))
}

func (h *Handler) listDatabases(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	dbs, err := h.kusto.ListDatabases(r.Context(), kp.ref())
	if err != nil {
		writeErr(w, err)
		return
	}

	resources := make([]any, len(dbs))
	for i := range dbs {
		resources[i] = toDatabaseResource(&dbs[i])
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, resources))
}

func (req *databaseRequest) input() driver.DatabaseInput {
	return driver.DatabaseInput{
		Location:         req.Location,
		SoftDeletePeriod: req.Properties.SoftDeletePeriod,
		HotCachePeriod:   req.Properties.HotCachePeriod,
		IsFollowed:       req.Properties.IsFollowed,
	}
}

func toDatabaseResource(db *driver.Database) databaseResource {
	resourceType := idSegClusters + "/" + db.ClusterName + "/" + idSegDatabases

	return databaseResource{
		ID:       azurearm.BuildResourceID(db.Subscription, db.ResourceGroup, providerName, resourceType, db.Name),
		Name:     db.ClusterName + "/" + db.Name,
		Type:     dbResourceType,
		Kind:     kindReadWrite,
		Location: db.Location,
		Properties: databaseProperties{
			SoftDeletePeriod:  db.SoftDeletePeriod,
			HotCachePeriod:    db.HotCachePeriod,
			ProvisioningState: provisioningSucceeded,
			IsFollowed:        db.IsFollowed,
		},
	}
}
