package storageaccount

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func isOperationsPath(path string) bool {
	return strings.EqualFold(strings.Trim(path, "/"), operationsPath)
}

// serveOperations handles GET /providers/Microsoft.Storage/operations.
func (h *Handler) serveOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))

		return
	}

	store, ok := h.bucket.(storagedriver.AzureOperations)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "storage operations not supported"))

		return
	}

	ops, err := store.ListOperations(r.Context())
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
