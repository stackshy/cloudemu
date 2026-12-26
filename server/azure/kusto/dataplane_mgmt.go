package kusto

import (
	"net/http"
)

// serveMgmt serves a control command (/v1/rest/mgmt).
func (h *DataPlaneHandler) serveMgmt(w http.ResponseWriter, r *http.Request, req dataRequest) {
	tables, err := h.tables.RunControlCommand(r.Context(), queryDatabase(r, req.DB), req.CSL)
	if err != nil {
		writeMgmtError(w, err)
		return
	}

	writeV1(w, tables)
}
