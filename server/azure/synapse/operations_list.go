package synapse

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

type synapseOperationDisplayWire struct {
	Provider    string `json:"provider"`
	Resource    string `json:"resource"`
	Operation   string `json:"operation"`
	Description string `json:"description"`
}

// synapseOperationWire matches armsynapse.AvailableRpOperation. Note that
// Microsoft.Synapse/operations returns a bare JSON array and encodes
// isDataAction as a string ("true"/"false").
type synapseOperationWire struct {
	Name         string                      `json:"name"`
	Origin       string                      `json:"origin,omitempty"`
	IsDataAction string                      `json:"isDataAction,omitempty"`
	Display      synapseOperationDisplayWire `json:"display"`
}

// serveOperations handles GET /providers/Microsoft.Synapse/operations.
func (h *Handler) serveOperations(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}

	ops, err := h.synapse.ListOperations(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]synapseOperationWire, 0, len(ops))
	for i := range ops {
		out = append(out, synapseOperationWire{
			Name:         ops[i].Name,
			Origin:       ops[i].Origin,
			IsDataAction: ops[i].IsDataAction,
			Display: synapseOperationDisplayWire{
				Provider:    ops[i].Provider,
				Resource:    ops[i].Resource,
				Operation:   ops[i].Operation,
				Description: ops[i].Description,
			},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
