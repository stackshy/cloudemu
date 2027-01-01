package datafactory

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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
