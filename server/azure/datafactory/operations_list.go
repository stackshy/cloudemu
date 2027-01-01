package datafactory

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// serveOperations handles GET /providers/Microsoft.DataFactory/operations.
func (h *Handler) serveOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)

		return
	}

	ops, err := h.df.ListOperations(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]azurearm.RPOperation, 0, len(ops))
	for i := range ops {
		out = append(out, azurearm.RPOperation{
			Name:   ops[i].Name,
			Origin: ops[i].Origin,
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
