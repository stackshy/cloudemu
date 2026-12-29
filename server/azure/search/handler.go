// Package search implements the Azure AI Search REST APIs as
// server.Handlers: the Microsoft.Search ARM control plane (service lifecycle,
// admin/query keys, private links) and the {service}.search.windows.net data
// plane (indexes, documents, indexers, data sources, skillsets, synonym maps,
// aliases, service statistics).
//
// Real armsearch clients (and the azsearch data-plane client) configured with a
// custom endpoint hit these handlers the same way they hit management.azure.com
// and {service}.search.windows.net.
package search

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	srchdriver "github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

const searchProvider = "Microsoft.Search"

// Account sub-resource collections under a search service.
const (
	subAdminKeys   = "listAdminKeys"
	subRegenerate  = "regenerateAdminKey"
	subListQuery   = "listQueryKeys"
	subCreateQuery = "createQueryKey"
	subDeleteQuery = "deleteQueryKey"
	collSharedLink = "sharedPrivateLinkResources"
	collPEC        = "privateEndpointConnections"

	// childMaxDepth is the deepest child route: searchServices/{s}/{child}/{name}.
	childMaxDepth = 3
)

// ControlHandler serves Microsoft.Search/searchServices ARM requests.
type ControlHandler struct {
	svc srchdriver.SearchControl
}

// NewControl returns a control-plane handler backed by svc.
func NewControl(svc srchdriver.SearchControl) *ControlHandler {
	return &ControlHandler{svc: svc}
}

// claims accepts Microsoft.Search/searchServices ARM paths.
func (*ControlHandler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == searchProvider && rp.ResourceType == "searchServices"
}

// Routes declares the ARM resource types the handler serves.
func (h *ControlHandler) Routes() []server.Route {
	return server.ARMRoutes(searchProvider, h.claims, "searchServices")
}

// ServeHTTP routes by path shape and method.
func (h *ControlHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))

		return
	}

	if rp.SubResource != "" && azurearm.TooDeep(w, r, &rp, childMaxDepth) {
		return
	}

	switch {
	case rp.ResourceName == "":
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		h.listServices(w, r, &rp)
	case rp.SubResource == "":
		h.serveService(w, r, &rp)
	case rp.SubResource == collSharedLink:
		h.serveSharedLink(w, r, &rp)
	case rp.SubResource == collPEC:
		h.servePEC(w, r, &rp)
	default:
		h.serveServiceAction(w, r, &rp)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}

func serviceJSON(s *srchdriver.Service) map[string]any {
	out := map[string]any{
		"id": s.ID, "name": s.Name, "type": searchProvider + "/searchServices",
		"location": s.Location, "tags": s.Tags,
		"sku": map[string]any{"name": s.SKUName},
		"properties": map[string]any{
			"replicaCount": s.ReplicaCount, "partitionCount": s.PartitionCount,
			"hostingMode": s.HostingMode, "status": s.Status,
			"provisioningState": s.ProvisioningState,
			"disableLocalAuth":  s.DisableLocalAuth,
			"endpoint":          s.Endpoint,
		},
	}

	if s.Identity != nil {
		out["identity"] = s.Identity
	}

	return out
}

func (h *ControlHandler) serveService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createService(w, r, rp)
	case http.MethodGet:
		h.getService(w, r, rp)
	case http.MethodPatch:
		h.patchService(w, r, rp)
	case http.MethodDelete:
		h.deleteService(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *ControlHandler) createService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body struct {
		Location string `json:"location"`
		SKU      *struct {
			Name string `json:"name"`
		} `json:"sku"`
		Tags       map[string]string       `json:"tags"`
		Identity   *azureidentity.Identity `json:"identity"`
		Properties *struct {
			ReplicaCount     int    `json:"replicaCount"`
			PartitionCount   int    `json:"partitionCount"`
			HostingMode      string `json:"hostingMode"`
			DisableLocalAuth *bool  `json:"disableLocalAuth"`
		} `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := srchdriver.ServiceConfig{
		Name:          rp.ResourceName,
		ResourceGroup: rp.ResourceGroup,
		Location:      body.Location,
		Identity:      body.Identity,
		Tags:          body.Tags,
	}
	if body.SKU != nil {
		cfg.SKUName = body.SKU.Name
	}

	if body.Properties != nil {
		cfg.ReplicaCount = body.Properties.ReplicaCount
		cfg.PartitionCount = body.Properties.PartitionCount
		cfg.HostingMode = body.Properties.HostingMode
		cfg.DisableLocalAuth = body.Properties.DisableLocalAuth
	}

	s, err := h.svc.CreateService(r.Context(), cfg)
	writeRes(w, serviceJSON, s, err)
}

func (h *ControlHandler) getService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	s, err := h.svc.GetService(r.Context(), rp.ResourceGroup, rp.ResourceName)
	writeRes(w, serviceJSON, s, err)
}

func (h *ControlHandler) patchService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body struct {
		Tags       map[string]string       `json:"tags"`
		Identity   *azureidentity.Identity `json:"identity"`
		Properties *struct {
			ReplicaCount     int   `json:"replicaCount"`
			PartitionCount   int   `json:"partitionCount"`
			DisableLocalAuth *bool `json:"disableLocalAuth"`
		} `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	upd := srchdriver.ServiceUpdate{
		Identity: body.Identity,
		Tags:     body.Tags,
	}
	if body.Properties != nil {
		upd.ReplicaCount = body.Properties.ReplicaCount
		upd.PartitionCount = body.Properties.PartitionCount
		upd.DisableLocalAuth = body.Properties.DisableLocalAuth
	}

	s, err := h.svc.UpdateService(r.Context(), rp.ResourceGroup, rp.ResourceName, upd)
	writeRes(w, serviceJSON, s, err)
}

func (h *ControlHandler) deleteService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if err := h.svc.DeleteService(r.Context(), rp.ResourceGroup, rp.ResourceName); err != nil {
		if cerrors.IsNotFound(err) {
			w.WriteHeader(http.StatusNoContent)

			return
		}

		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{})
}

func (h *ControlHandler) listServices(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var (
		svcs []srchdriver.Service
		err  error
	)

	if rp.ResourceGroup == "" {
		svcs, err = h.svc.ListServices(r.Context())
	} else {
		svcs, err = h.svc.ListServicesByResourceGroup(r.Context(), rp.ResourceGroup)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(svcs))
	for i := range svcs {
		out = append(out, serviceJSON(&svcs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": out})
}

// writeErr answers a driver error. A changed location is 409
// InvalidResourceLocation in ARM.
func writeErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonInvalidResourceLocation))

		return
	}

	azurearm.WriteCErr(w, err)
}

// writeRes writes a created/fetched resource or maps the error.
func writeRes[T any](w http.ResponseWriter, toJSON func(*T) map[string]any, res *T, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toJSON(res))
}
