package kusto

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// serveMgmt serves a control command (/v1/rest/mgmt).
func (h *DataPlaneHandler) serveMgmt(w http.ResponseWriter, r *http.Request, req dataRequest) {
	db := driver.QueryDatabase{Cluster: clusterFromHost(r.Host), Name: req.DB}

	tables, err := h.tables.RunControlCommand(r.Context(), db, req.CSL)
	if err != nil {
		writeMgmtError(w, err)
		return
	}

	writeV1(w, tables)
}

// writeMgmtError maps a canonical error to the matching Kusto data-plane HTTP
// status and OneApiErrors body.
func writeMgmtError(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		writeDataError(w, http.StatusNotFound, "EntityNotFound", cerrors.Message(err))
	case cerrors.IsAlreadyExists(err):
		writeDataError(w, http.StatusConflict, "EntityAlreadyExists", cerrors.Message(err))
	default:
		writeDataError(w, http.StatusBadRequest, "BadRequest", cerrors.Message(err))
	}
}
