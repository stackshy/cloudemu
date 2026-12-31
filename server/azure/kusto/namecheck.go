package kusto

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

const (
	segLocations = "locations"
	segCheckName = "checkNameAvailability"
)

type checkNameRequest struct {
	Name string `json:"name"`
}

type checkNameResponse struct {
	Name          string `json:"name"`
	NameAvailable bool   `json:"nameAvailable"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message,omitempty"`
}

// nameCheckLocation returns the location of the cluster name check,
// /subscriptions/{s}/providers/Microsoft.Kusto/locations/{l}/checkNameAvailability.
func nameCheckLocation(path string) (string, bool) {
	rp, ok := azurearm.ParsePath(path)
	if !ok || !eq(rp.Provider, providerName) || !eq(rp.ResourceType, segLocations) || !eq(rp.SubResource, segCheckName) {
		return "", false
	}

	return rp.ResourceName, true
}

func (h *Handler) checkClusterName(w http.ResponseWriter, r *http.Request, location string) {
	name, ok := decodeNameCheck(w, r)
	if !ok {
		return
	}

	out, err := h.kusto.CheckClusterName(r.Context(), location, name)
	writeNameCheck(w, name, out, err)
}

func (h *Handler) checkDatabaseName(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	name, ok := decodeNameCheck(w, r)
	if !ok {
		return
	}

	out, err := h.kusto.CheckDatabaseName(r.Context(), kp.ref(), name)
	writeNameCheck(w, name, out, err)
}

func decodeNameCheck(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return "", false
	}

	var req checkNameRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return "", false
	}

	return req.Name, true
}

func writeNameCheck(w http.ResponseWriter, name string, out driver.NameCheck, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, checkNameResponse{
		Name: name, NameAvailable: out.Available, Reason: out.Reason, Message: out.Message,
	})
}
