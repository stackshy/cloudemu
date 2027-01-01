// Package managedgrafana serves the Azure Managed Grafana ARM API
// (Microsoft.Dashboard/grafana). Real armdashboard GrafanaClient requests hit
// this handler the same way they hit management.azure.com.
//
// Real Azure runs CreateOrUpdate/Update/Delete as long-running operations; the
// emulator completes them synchronously (sync-200/201) with
// provisioningState=Succeeded, so there is no LRO plumbing to wire.
package managedgrafana

import (
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/managedgrafana/driver"
)

const (
	providerName = "Microsoft.Dashboard"
	resourceType = "grafana"
	armType      = providerName + "/" + resourceType
)

// Handler serves Microsoft.Dashboard/grafana ARM requests.
type Handler struct {
	store driver.ManagedGrafana
}

// New returns a grafana handler backed by store.
func New(store driver.ManagedGrafana) *Handler {
	return &Handler{store: store}
}

// claims reports whether r targets a grafana ARM URL. The provider and type are
// matched case-insensitively because SDK URL templates and hand-written tooling
// differ in casing.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return strings.EqualFold(rp.Provider, providerName) &&
		strings.EqualFold(rp.ResourceType, resourceType)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceType)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	// A collection URL (no resource name) is a list: by resource group when the
	// path carried one, otherwise by subscription.
	if rp.ResourceName == "" {
		h.list(w, r, &rp)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, &rp)
	case http.MethodPatch:
		h.update(w, r, &rp)
	case http.MethodGet:
		h.get(w, r, &rp)
	case http.MethodDelete:
		h.delete(w, r, &rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req grafanaRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := inputFromRequest(&req)

	s, created, err := h.store.CreateOrUpdate(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, req.Location, &in)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toResponse(&s))
}

// update applies an ARM PATCH: only the supplied fields are overlaid onto the
// stored resource; the computed ids, the immutable location and unmentioned
// fields are preserved. A PATCH on a missing resource is a 404.
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existing, err := h.store.Get(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req grafanaRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := mergePatch(&existing, &req)

	s, _, err := h.store.CreateOrUpdate(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, existing.Location, &in)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(&s))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	s, err := h.store.Get(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(&s))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.store.Delete(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// ARM DELETE is idempotent: a missing resource returns 204 No Content, a
	// deleted one returns 200 OK. The armdashboard client accepts both.
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var (
		items []driver.Grafana
		err   error
	)

	if rp.ResourceGroup != "" {
		items, err = h.store.ListByResourceGroup(r.Context(), rp.Subscription, rp.ResourceGroup)
	} else {
		items, err = h.store.ListBySubscription(r.Context(), rp.Subscription)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := listResponse{Value: make([]grafanaResponse, 0, len(items))}
	for i := range items {
		out.Value = append(out.Value, toResponse(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// inputFromRequest builds a create/update Input from a PUT body. Pointer fields
// are carried through verbatim so an absent field falls back to the default
// value in the driver.
func inputFromRequest(req *grafanaRequest) driver.Input {
	in := driver.Input{
		Tags:     req.Tags,
		Sku:      toDriverSku(req.Sku),
		Identity: toDriverIdentity(req.Identity),
	}

	if req.Properties != nil {
		in.PublicNetworkAccess = req.Properties.PublicNetworkAccess
		in.ZoneRedundancy = req.Properties.ZoneRedundancy
		in.APIKey = req.Properties.APIKey
		in.DeterministicOutIP = req.Properties.DeterministicOutboundIP
		in.DomainNameLabelScope = req.Properties.DomainNameLabelScope
		in.GrafanaMajorVersion = req.Properties.GrafanaMajorVersion

		if req.Properties.GrafanaIntegrations != nil {
			ids := integrationIDs(req.Properties.GrafanaIntegrations)
			in.MonitorWorkspaceIDs = &ids
		}
	}

	return in
}

// mergePatch builds the Input for a PATCH: the stored resource fills in every
// field the request leaves out, so the driver's full-replace create/update
// changes only what the PATCH names. Location is immutable and always comes
// from the stored resource.
func mergePatch(existing *driver.Grafana, req *grafanaRequest) driver.Input {
	in := inputFromExisting(existing)

	if req.Tags != nil {
		in.Tags = req.Tags
	}

	if req.Sku != nil {
		in.Sku = toDriverSku(req.Sku)
	}

	if req.Identity != nil {
		in.Identity = toDriverIdentity(req.Identity)
	}

	if req.Properties != nil {
		mergeProperties(&in, req.Properties)
	}

	return in
}

// inputFromExisting builds a full Input from the stored resource, so a PATCH
// keeps every field it does not name.
func inputFromExisting(s *driver.Grafana) driver.Input {
	in := driver.Input{
		Tags:                 s.Tags,
		Sku:                  s.Sku,
		Identity:             identityInputFrom(s.Identity),
		PublicNetworkAccess:  stringPtr(s.PublicNetworkAccess),
		ZoneRedundancy:       stringPtr(s.ZoneRedundancy),
		APIKey:               stringPtr(s.APIKey),
		DeterministicOutIP:   stringPtr(s.DeterministicOutboundIP),
		DomainNameLabelScope: stringPtr(s.DomainNameLabelScope),
		GrafanaMajorVersion:  stringPtr(s.GrafanaMajorVersion),
	}

	if len(s.MonitorWorkspaceIDs) > 0 {
		ids := slices.Clone(s.MonitorWorkspaceIDs)
		in.MonitorWorkspaceIDs = &ids
	}

	return in
}

// mergeProperties overlays the properties present in p onto in.
func mergeProperties(in *driver.Input, p *propertiesRequest) {
	if p.PublicNetworkAccess != nil {
		in.PublicNetworkAccess = p.PublicNetworkAccess
	}

	if p.ZoneRedundancy != nil {
		in.ZoneRedundancy = p.ZoneRedundancy
	}

	if p.APIKey != nil {
		in.APIKey = p.APIKey
	}

	if p.DeterministicOutboundIP != nil {
		in.DeterministicOutIP = p.DeterministicOutboundIP
	}

	if p.DomainNameLabelScope != nil {
		in.DomainNameLabelScope = p.DomainNameLabelScope
	}

	if p.GrafanaMajorVersion != nil {
		in.GrafanaMajorVersion = p.GrafanaMajorVersion
	}

	if p.GrafanaIntegrations != nil {
		ids := integrationIDs(p.GrafanaIntegrations)
		in.MonitorWorkspaceIDs = &ids
	}
}

// stringPtr returns a pointer to v, or nil when v is empty.
func stringPtr(v string) *string {
	if v == "" {
		return nil
	}

	return &v
}

// identityInputFrom rebuilds a create/update identity input from a stored
// identity. Only the type and the user-assigned id keys are carried, so the
// mock re-mints the same deterministic ids.
func identityInputFrom(in *driver.Identity) *driver.Identity {
	if in == nil {
		return nil
	}

	out := &driver.Identity{Type: in.Type}

	if len(in.UserAssigned) > 0 {
		out.UserAssigned = make(map[string]driver.UserAssignedValue, len(in.UserAssigned))
		for id := range in.UserAssigned {
			out.UserAssigned[id] = driver.UserAssignedValue{}
		}
	}

	return out
}
