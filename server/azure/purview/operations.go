package purview

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

type operationDisplayWire struct {
	Provider    string `json:"provider"`
	Resource    string `json:"resource"`
	Operation   string `json:"operation"`
	Description string `json:"description"`
}

type operationWire struct {
	Name         string               `json:"name"`
	IsDataAction bool                 `json:"isDataAction"`
	Origin       string               `json:"origin,omitempty"`
	Display      operationDisplayWire `json:"display"`
}

type operationListWire struct {
	Value []operationWire `json:"value"`
}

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

	out := make([]operationWire, 0, len(ops))
	for i := range ops {
		out = append(out, operationWire{
			Name:         ops[i].Name,
			IsDataAction: ops[i].IsDataAction,
			Origin:       ops[i].Origin,
			Display: operationDisplayWire{
				Provider:    ops[i].Provider,
				Resource:    ops[i].Resource,
				Operation:   ops[i].Operation,
				Description: ops[i].Description,
			},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, operationListWire{Value: out})
}
