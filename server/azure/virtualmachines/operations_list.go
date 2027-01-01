package virtualmachines

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

type operationDisplayWire struct {
	Provider    string `json:"provider"`
	Resource    string `json:"resource"`
	Operation   string `json:"operation"`
	Description string `json:"description"`
}

type operationWire struct {
	Name    string               `json:"name"`
	Origin  string               `json:"origin,omitempty"`
	Display operationDisplayWire `json:"display"`
}

type operationListWire struct {
	Value []operationWire `json:"value"`
}

// serveOperations handles GET /providers/Microsoft.Compute/operations.
func (h *Handler) serveOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))

		return
	}

	store, ok := h.compute.(computedriver.AzureOperations)
	if !ok {
		writeNotImplemented(w, resourceTypeOperations)

		return
	}

	ops, err := store.ListOperations(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]operationWire, 0, len(ops))
	for i := range ops {
		out = append(out, operationWire{
			Name:   ops[i].Name,
			Origin: ops[i].Origin,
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
