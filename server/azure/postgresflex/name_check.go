package postgresflex

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	resourceCheckName = "checkNameAvailability"
	serverNameType    = providerName + "/" + resourceFlexibleServers
)

type nameCheckBody struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type nameCheckResult struct {
	NameAvailable bool   `json:"nameAvailable"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message"`
	Name          string `json:"name"`
	Type          string `json:"type"`
}

// isNameCheck matches /subscriptions/{s}/providers/Microsoft.DBforPostgreSQL
// [/locations/{location}]/checkNameAvailability.
func isNameCheck(rp *azurearm.ResourcePath) bool {
	if rp.ResourceGroup != "" {
		return false
	}

	return (rp.ResourceType == resourceCheckName && rp.ResourceName == "") ||
		(rp.ResourceType == resourceTypeLocations && rp.SubResource == resourceCheckName)
}

func (h *Handler) serveCheckName(w http.ResponseWriter, r *http.Request) {
	checker, ok := h.db.(rdsdriver.ServerNameChecker)
	if !ok {
		writeUnsupported(w, resourceCheckName)
		return
	}

	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body nameCheckBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if !strings.EqualFold(body.Type, serverNameType) {
		azurearm.WriteError(w, http.StatusBadRequest, rdsdriver.AzureCodeInvalidParameterValue,
			"type must be "+serverNameType)

		return
	}

	res, err := checker.CheckServerName(r.Context(), body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, nameCheckResult{
		NameAvailable: res.Available, Reason: res.Reason, Message: res.Message, Name: body.Name, Type: body.Type,
	})
}

// writeErr writes err with the ARM code it names, or with the default code of
// its canonical error.
func writeErr(w http.ResponseWriter, err error) {
	var ae *rdsdriver.AzureServerError
	if errors.As(err, &ae) && cerrors.IsInvalidArgument(err) {
		azurearm.WriteError(w, http.StatusBadRequest, ae.Code, cerrors.Message(err))
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeDeleted answers a DELETE: 202, or 204 when there was nothing to delete.
func writeDeleted(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, err error) {
	switch {
	case err == nil:
		writeAccepted(w, r, rp, nil)
	case cerrors.IsNotFound(err):
		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, err)
	}
}

func writeList[T, A any](w http.ResponseWriter, items []T, err error, convert func(*T) A) {
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]A, 0, len(items))
	for i := range items {
		out = append(out, convert(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, armList[A]{Value: out})
}
