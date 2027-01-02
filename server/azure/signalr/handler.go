// Package signalr serves the Azure SignalR Service ARM API
// (Microsoft.SignalRService/signalR). Real armsignalr SignalRClient requests hit
// this handler the same way they hit management.azure.com.
//
// Every operation completes in-line: CreateOrUpdate, Delete and the actions.
// Only regenerateKey answers as a long-running operation, because the SDKs
// accept nothing but 202 from it.
package signalr

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/signalr/driver"
)

const (
	providerName = "Microsoft.SignalRService"
	resourceType = "signalR"
	armType      = providerName + "/" + resourceType

	// actionDepth is the depth of an action on a resource: signalR/{name}/{action}.
	actionDepth = 2
)

// Handler serves Microsoft.SignalRService/signalR ARM requests.
type Handler struct {
	store driver.SignalRService
}

// New returns a signalR handler backed by store.
func New(store driver.SignalRService) *Handler {
	return &Handler{store: store}
}

// claims reports whether r targets a signalR ARM URL. The provider and type are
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

	// Sub-resource POST actions on a named resource (listKeys, regenerateKey, restart).
	if rp.SubResource != "" {
		h.serveAction(w, r, &rp)
		return
	}

	// A collection URL (no resource name) is a list: by resource group when the
	// path carried one, otherwise by subscription.
	if rp.ResourceName == "" {
		h.list(w, r, &rp)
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

// serveAction routes the POST sub-resource actions on a named signalR resource.
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	switch rp.SubResource {
	case "restart":
		if azurearm.TooDeep(w, r, rp, actionDepth) {
			return
		}

		if err := h.store.Restart(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	case "listKeys":
		h.listKeys(w, r, rp)
	case "regenerateKey":
		h.regenerateKey(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, "unknown action "+rp.SubResource))
	}
}

func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req signalRRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := inputFromRequest(&req)

	s, created, err := h.store.CreateOrUpdate(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, &in)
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
// stored resource; the computed ids and unmentioned fields are preserved. A
// PATCH on a missing resource is a 404.
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existing, err := h.store.Get(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req signalRRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := mergePatch(&existing, &req)

	s, _, err := h.store.CreateOrUpdate(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, &in)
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
	// deleted one returns 200 OK. The armsignalr client accepts both.
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	s, err := h.store.Get(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toKeysResponse(&s))
}

// regenerateKey answers 202 with the new keys and a Location URL, whose poll
// returns the keys again.
func (h *Handler) regenerateKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, actionDepth) {
		return
	}

	exists := func() bool {
		_, err := h.store.Get(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
		}

		return err == nil
	}

	var req regenerateKeyRequest
	if !azurearm.DecodeJSONFor(w, r, &req, exists) {
		return
	}

	s, err := h.store.RegenerateKey(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, req.KeyType)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteAsyncUpdate(w, r, toKeysResponse(&s))
}

// OperationResults renders the results of SignalR operations.
type OperationResults struct{}

// RenderOperationResult returns the keys after a key rotation, the only
// operation with a result.
func (OperationResults) RenderOperationResult(op *opdriver.Operation) (json.RawMessage, error) {
	if op.Result == nil {
		return nil, nil
	}

	var s driver.SignalR
	if err := json.Unmarshal(op.Result, &s); err != nil {
		return nil, err
	}

	return json.Marshal(toKeysResponse(&s))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var (
		items []driver.SignalR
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

	out := listResponse{Value: make([]signalRResponse, 0, len(items))}
	for i := range items {
		out.Value = append(out.Value, toResponse(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// inputFromRequest builds a full create/update Input from a request body.
func inputFromRequest(req *signalRRequest) driver.Input {
	in := driver.Input{
		Location: req.Location,
		Tags:     req.Tags,
		Kind:     req.Kind,
		Sku:      toDriverSku(req.Sku),
		Identity: toDriverIdentity(req.Identity),
	}

	applyProperties(&in, req.Properties)

	return in
}

// applyProperties overlays a properties block onto in.
func applyProperties(in *driver.Input, p *propertiesRequest) {
	if p == nil {
		return
	}

	in.Cors = toDriverCors(p.Cors)
	in.Features = toDriverFeatures(p.Features)
	in.Upstream = toDriverUpstream(p.Upstream)
	in.PublicNetworkAccess = p.PublicNetworkAccess
	in.DisableLocalAuth = p.DisableLocalAuth
	in.DisableAadAuth = p.DisableAadAuth

	if p.TLS != nil {
		in.TLSClientCertEnabled = p.TLS.ClientCertEnabled
	}

	if p.Serverless != nil {
		timeout := p.Serverless.ConnectionTimeoutInSeconds
		in.ServerlessTimeout = &timeout
	}
}

// mergePatch overlays the fields present in req onto the stored resource,
// producing the Input for a create-or-update that preserves everything the PATCH
// did not mention. An omitted location preserves the stored value; a supplied
// location is forwarded so a mismatch is rejected.
func mergePatch(existing *driver.SignalR, req *signalRRequest) driver.Input {
	in := inputFromExisting(existing)

	if req.Location != "" {
		in.Location = req.Location
	}

	if req.Tags != nil {
		in.Tags = req.Tags
	}

	if req.Kind != "" {
		in.Kind = req.Kind
	}

	if req.Sku != nil {
		in.Sku = toDriverSku(req.Sku)
	}

	if req.Identity != nil {
		in.Identity = toDriverIdentity(req.Identity)
	}

	mergeProperties(&in, req.Properties)

	return in
}

// mergeProperties overlays the properties present in p onto in.
func mergeProperties(in *driver.Input, p *propertiesRequest) {
	if p == nil {
		return
	}

	if p.Cors != nil {
		in.Cors = toDriverCors(p.Cors)
	}

	if p.Features != nil {
		in.Features = toDriverFeatures(p.Features)
	}

	if p.Upstream != nil {
		in.Upstream = toDriverUpstream(p.Upstream)
	}

	if p.PublicNetworkAccess != "" {
		in.PublicNetworkAccess = p.PublicNetworkAccess
	}

	if p.DisableLocalAuth != nil {
		in.DisableLocalAuth = p.DisableLocalAuth
	}

	if p.DisableAadAuth != nil {
		in.DisableAadAuth = p.DisableAadAuth
	}

	if p.TLS != nil {
		in.TLSClientCertEnabled = p.TLS.ClientCertEnabled
	}

	if p.Serverless != nil {
		timeout := p.Serverless.ConnectionTimeoutInSeconds
		in.ServerlessTimeout = &timeout
	}
}

// inputFromExisting rebuilds a create/update input from a stored resource so a
// PATCH that omits a field preserves it. The identity type and user-assigned id
// keys are carried; the mock re-mints the ids deterministically.
func inputFromExisting(s *driver.SignalR) driver.Input {
	in := driver.Input{
		Location:             s.Location,
		Tags:                 s.Tags,
		Kind:                 s.Kind,
		Sku:                  s.Sku,
		Identity:             identityInputFrom(s.Identity),
		Cors:                 s.Cors,
		Features:             s.Features,
		Upstream:             s.Upstream,
		PublicNetworkAccess:  s.PublicNetworkAccess,
		DisableLocalAuth:     s.DisableLocalAuth,
		DisableAadAuth:       s.DisableAadAuth,
		TLSClientCertEnabled: s.TLSClientCertEnabled,
	}

	timeout := s.ServerlessTimeout
	in.ServerlessTimeout = &timeout

	return in
}

// identityInputFrom rebuilds a create/update identity input from a stored
// identity. Only the type and the user-assigned id keys are carried.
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
