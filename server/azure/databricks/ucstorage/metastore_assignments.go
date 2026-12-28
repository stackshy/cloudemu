package ucstorage

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

type assignmentView struct {
	WorkspaceID        int64  `json:"workspace_id"`
	MetastoreID        string `json:"metastore_id"`
	DefaultCatalogName string `json:"default_catalog_name"`
}

type assignMetastoreRequest struct {
	MetastoreID        string `json:"metastore_id"`
	DefaultCatalogName string `json:"default_catalog_name"`
}

// serveCurrent answers the assignment or the metastore of the workspace.
func (h *Handler) serveCurrent(w http.ResponseWriter, r *http.Request, res string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	ctx := r.Context()

	if res == resMetastoreSummary {
		m, err := h.dp.MetastoreSummary(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, m, err, viewMetastore)

		return
	}

	a, err := h.dp.CurrentMetastore(ctx, scope.DataPlaneID(ctx))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	id, err := strconv.ParseInt(a.WorkspaceID, 10, 64)
	if err != nil {
		err = cerrors.Newf(cerrors.Internal, "workspace id %s is not a number", a.WorkspaceID)
	}

	databricks.Reply(w, a, err, func(a *driver.MetastoreAssignment) assignmentView {
		return assignmentView{WorkspaceID: id, MetastoreID: a.MetastoreID, DefaultCatalogName: a.DefaultCatalogName}
	})
}

// serveAssignment handles /workspaces/{workspace_id}/metastore.
func (h *Handler) serveAssignment(w http.ResponseWriter, r *http.Request, workspaceID string, parts []string) {
	if len(parts) != idxSub+1 || parts[idxSub] != subMetastore {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonDatabricksEndpointNotFound, "unsupported path"))

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		var in assignMetastoreRequest
		if !decode(w, r, &in) {
			return
		}

		databricks.ReplyEmpty(w, h.dp.AssignMetastore(ctx, scope.DataPlaneID(ctx), driver.MetastoreAssignment{
			WorkspaceID: workspaceID, MetastoreID: in.MetastoreID, DefaultCatalogName: in.DefaultCatalogName,
		}))
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.UnassignMetastore(ctx, scope.DataPlaneID(ctx), workspaceID, r.URL.Query().Get("metastore_id")))
	default:
		methodNotAllowed(w)
	}
}
