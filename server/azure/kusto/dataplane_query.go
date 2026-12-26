package kusto

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// serveQuery serves a query (/v1|v2/rest/query).
func (h *DataPlaneHandler) serveQuery(w http.ResponseWriter, r *http.Request, req dataRequest) {
	db := driver.QueryDatabase{Cluster: clusterFromHost(r.Host), Name: req.DB}

	t, err := h.tables.RunQuery(r.Context(), db, req.CSL)
	if cerrors.GetCode(err) == cerrors.Unimplemented {
		writeDataError(w, http.StatusNotImplemented, "NotImplemented", cerrors.Message(err))
		return
	}

	if err != nil {
		writeMgmtError(w, err)
		return
	}

	if dataPath(r.URL.Path) == pathQueryV2 {
		writeV2(w, t)
		return
	}

	writeV1(w, []driver.Table{*t})
}
