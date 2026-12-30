package synapse

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

// sqlControlName is the only name the setting has.
const sqlControlName = "default"

// serveSQLControl serves the managed identity SQL control setting. A PUT is
// done at once, so the armsynapse BeginCreateOrUpdate poller ends on its 200.
func (h *Handler) serveSQLControl(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.SubResourceAction != "" {
		azurearm.WriteUnknownType(w, r, rp)
		return
	}

	if !strings.EqualFold(rp.SubResourceName, sqlControlName) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "managed identity SQL control setting not found: "+rp.SubResourceName))

		return
	}

	switch r.Method {
	case http.MethodPut:
		var req sqlControlRequest
		if !azurearm.DecodeJSON(w, r, &req) {
			return
		}

		s, err := h.synapse.SetSQLControl(r.Context(), workspaceRef(rp), req.Properties.Grant.DesiredState)
		writeResource(w, http.StatusOK, s, err, toSQLControlResponse)
	case http.MethodGet:
		s, err := h.synapse.GetSQLControl(r.Context(), workspaceRef(rp))
		writeResource(w, http.StatusOK, s, err, toSQLControlResponse)
	default:
		methodNotAllowed(w)
	}
}

func toSQLControlResponse(s *driver.SQLControl) sqlControlResponse {
	return sqlControlResponse{
		ID:         s.ID,
		Name:       sqlControlName,
		Type:       armTypeSQLControl,
		Properties: sqlControlProps{Grant: sqlControlGrant{DesiredState: s.DesiredState, ActualState: s.ActualState}},
	}
}
