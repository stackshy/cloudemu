package kusto

import (
	"net/http"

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

