package purview

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// serveOperations handles GET /providers/Microsoft.Purview/operations.
func (h *Handler) serveOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))

		return
	}

	ops, err := h.store.ListOperations(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]azurearm.RPOperation, 0, len(ops))

	for i := range ops {
		isDataAction := ops[i].IsDataAction
		out = append(out, azurearm.RPOperation{
			Name:         ops[i].Name,
			IsDataAction: &isDataAction,
			Origin:       ops[i].Origin,
			Display: azurearm.OperationDisplay{
				Provider:    ops[i].Provider,
				Resource:    ops[i].Resource,
				Operation:   ops[i].Operation,
				Description: ops[i].Description,
			},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, azurearm.RPOperationList{Value: out})
}
