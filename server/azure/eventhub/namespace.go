package eventhub

import (
	"encoding/json"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

func (h *Handler) serveNamespace(w http.ResponseWriter, r *http.Request, ep ehPath) {
	switch r.Method {
	case http.MethodPut:
		h.createNamespace(w, r, ep)
	case http.MethodPatch:
		h.updateNamespace(w, r, ep)
	case http.MethodGet:
		h.getNamespace(w, r, ep)
	case http.MethodDelete:
		// A 200 or 204 without an async header ends armeventhub's BeginDelete
		// poller on its first poll.
		existed, err := h.hubs.DeleteNamespace(r.Context(), ep.ref())
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// createNamespace serves the PUT LRO. armeventhub's NamespacesClient.
// BeginCreateOrUpdate wraps this in a poller; returning a synchronous 201/200
// whose body already carries provisioningState=Succeeded (and no
// Azure-AsyncOperation/Location header) makes PollUntilDone terminate on the
// first poll, so the poller never hangs.
func (h *Handler) createNamespace(w http.ResponseWriter, r *http.Request, ep ehPath) {
	var req createNamespaceRequest
	if !decodeBody(w, r, &req) {
		return
	}

	ns, created, err := h.hubs.CreateOrUpdateNamespace(r.Context(), ep.ref(), req.input())
	if err != nil {
		writeErr(w, err)
		return
	}

	// ARM answers the PUT of a new resource with 201 and an update with 200.
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toNamespaceResource(ns))
}

func (h *Handler) updateNamespace(w http.ResponseWriter, r *http.Request, ep ehPath) {
	var req createNamespaceRequest
	if !decodeBody(w, r, &req) {
		return
	}

	ns, err := h.hubs.UpdateNamespace(r.Context(), ep.ref(), req.input())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toNamespaceResource(ns))
}

func (req *createNamespaceRequest) input() driver.NamespaceInput {
	in := driver.NamespaceInput{
		Location: req.Location,
		Tags:     req.Tags,
		Settings: driver.NamespaceSettings{
			IsAutoInflateEnabled:   req.Properties.IsAutoInflateEnabled,
			MaximumThroughputUnits: req.Properties.MaximumThroughputUnits,
			KafkaEnabled:           req.Properties.KafkaEnabled,
			ZoneRedundant:          req.Properties.ZoneRedundant,
			DisableLocalAuth:       req.Properties.DisableLocalAuth,
		},
	}
	if req.SKU != nil {
		in.SKU = &driver.SKU{Name: req.SKU.Name, Tier: req.SKU.Tier, Capacity: req.SKU.Capacity}
	}

	return in
}

func (h *Handler) getNamespace(w http.ResponseWriter, r *http.Request, ep ehPath) {
	ns, err := h.hubs.GetNamespace(r.Context(), ep.ref())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toNamespaceResource(ns))
}

func (h *Handler) listNamespaces(w http.ResponseWriter, r *http.Request, ep ehPath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	namespaces, err := h.hubs.ListNamespaces(r.Context(), ep.sub, ep.rg)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]any, 0, len(namespaces))
	for i := range namespaces {
		out = append(out, toNamespaceResource(&namespaces[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, out))
}

func (h *Handler) checkNameAvailability(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var req checkNameRequest
	if !decodeBody(w, r, &req) {
		return
	}

	available, err := h.hubs.CheckNamespaceName(r.Context(), req.Name)
	if err != nil {
		writeErr(w, err)
		return
	}

	result := checkNameResult{NameAvailable: true, Reason: "None"}
	if !available {
		result = checkNameResult{Reason: "NameInUse", Message: "The specified name is already in use."}
	}

	azurearm.WriteJSON(w, http.StatusOK, result)
}

func toNamespaceResource(ns *driver.Namespace) namespaceResource {
	return namespaceResource{
		ID:       azurearm.BuildResourceID(ns.Subscription, ns.ResourceGroup, providerName, resourceType, ns.Name),
		Name:     ns.Name,
		Type:     providerName + "/Namespaces",
		Location: ns.Location,
		Tags:     ns.Tags,
		SKU:      &ehSKU{Name: ns.SKU.Name, Tier: ns.SKU.Tier, Capacity: ns.SKU.Capacity},
		SystemData: &systemData{
			CreatedAt:      &ns.CreatedAt,
			CreatedByType:  "Application",
			LastModifiedAt: &ns.UpdatedAt,
		},
		Properties: namespaceProperties{
			ProvisioningState:      ns.ProvisioningState,
			Status:                 ns.Status,
			ServiceBusEndpoint:     ns.ServiceBusEndpoint,
			MetricID:               ns.MetricID,
			IsAutoInflateEnabled:   ns.Settings.IsAutoInflateEnabled,
			MaximumThroughputUnits: ns.Settings.MaximumThroughputUnits,
			KafkaEnabled:           ns.Settings.KafkaEnabled,
			ZoneRedundant:          ns.Settings.ZoneRedundant,
			DisableLocalAuth:       ns.Settings.DisableLocalAuth,
			CreatedAt:              &ns.CreatedAt,
			UpdatedAt:              &ns.UpdatedAt,
		},
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return false
	}

	return true
}
