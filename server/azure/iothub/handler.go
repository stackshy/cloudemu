// Package iothub serves the Azure IoT Hub ARM API
// (Microsoft.Devices/IotHubs): the management-plane resource provider, the
// listkeys / getKeysForKeyName shared-access-key actions, and the nested
// event-hub consumer groups. Real armdeviceprovisioningservices / azure-sdk
// IotHubResourceClient and terraform-provider-azurerm requests hit this handler
// the same way they hit management.azure.com.
//
// Real Azure runs hub CreateOrUpdate and Delete as long-running operations; the
// emulator completes them synchronously (sync-200/201) with
// provisioningState=Succeeded and state=Active. Shared-access-policy keys are
// minted once at create, stored, and byte-stable across every listkeys call;
// they are never echoed on the plain hub GET.
package iothub

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/iothub/driver"
)

const (
	providerName = "Microsoft.Devices"
	hubType      = "IotHubs"
	typeName     = "checkNameAvailability"
	hubArmType   = providerName + "/" + hubType

	// eventsKey is the only valid key of the eventHubEndpoints map.
	eventsKey = "events"

	// segEventHubEndpoints / segConsumerGroups are the fixed path segments of the
	// consumer-group sub-tree (.../eventHubEndpoints/events/ConsumerGroups/{name}).
	segEventHubEndpoints = "eventhubendpoints"
	segConsumerGroups    = "consumergroups"

	// actionListKeys is the hub-level POST action returning all policy keys.
	actionListKeys = "listkeys"
	// segIotHubKeys is the sub-resource for a single policy's keys
	// (.../IotHubKeys/{keyName}/listkeys).
	segIotHubKeys = "iothubkeys"

	// cgTailLen is the segment count of a named consumer-group path tail
	// (eventHubEndpoints/events/ConsumerGroups/{name}).
	cgTailLen = 4
	// keysTailLen is the segment count of a getKeysForKeyName path tail
	// (IotHubKeys/{keyName}/listkeys).
	keysTailLen = 3
)

// Handler serves Microsoft.Devices/IotHubs (and nested consumer-group) ARM
// requests.
type Handler struct {
	store driver.IoTHubs
}

// New returns an IoT Hub handler backed by store.
func New(store driver.IoTHubs) *Handler {
	return &Handler{store: store}
}

// claims reports whether r targets an IoT Hub ARM URL. The provider and type
// are matched case-insensitively.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return strings.EqualFold(rp.Provider, providerName) &&
		(strings.EqualFold(rp.ResourceType, hubType) || isNameCheck(&rp))
}

// isNameCheck reports the subscription action checkNameAvailability.
func isNameCheck(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.ResourceType, typeName) && rp.ResourceGroup == "" && rp.ResourceName == ""
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	names := server.ARMRoutes(providerName, h.claims, typeName)
	names[0].Match.Methods = []string{http.MethodPost}

	return append(server.ARMRoutes(providerName, h.claims, hubType), names...)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	if isNameCheck(&rp) {
		h.checkNameAvailability(w, r)
		return
	}

	if rp.ResourceName == "" {
		h.listHubs(w, r, &rp)
		return
	}

	tail := hubTail(r.URL.Path, rp.ResourceName)
	if len(tail) == 0 {
		h.serveHub(w, r, &rp)
		return
	}

	h.serveSubResource(w, r, &rp, tail)
}

// checkNameAvailability answers whether a new hub can take the name.
func (h *Handler) checkNameAvailability(w http.ResponseWriter, r *http.Request) {
	var req nameRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	got, err := h.store.CheckNameAvailability(r.Context(), req.Name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, nameResponse{
		NameAvailable: got.Available, Reason: got.Reason, Message: got.Message,
	})
}

// serveSubResource routes the sub-resource tail below a named hub: the key
// actions and the consumer-group sub-tree.
func (h *Handler) serveSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, tail []string) {
	switch {
	case len(tail) == 1 && strings.EqualFold(tail[0], actionListKeys):
		h.listKeys(w, r, rp)
	case len(tail) == keysTailLen && strings.EqualFold(tail[0], segIotHubKeys) &&
		strings.EqualFold(tail[2], actionListKeys):
		h.getKeysForKeyName(w, r, rp, tail[1])
	case isConsumerGroupTail(tail):
		h.serveConsumerGroup(w, r, rp, tail)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType,
			"unknown sub-resource "+strings.Join(tail, "/")))
	}
}

// serveHub routes the top-level hub CRUD surface.
func (h *Handler) serveHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createHub(w, r, rp)
	case http.MethodPatch:
		h.updateHub(w, r, rp)
	case http.MethodGet:
		h.getHub(w, r, rp)
	case http.MethodDelete:
		h.deleteHub(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req hubRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := hubInputFromRequest(&req)
	in.IfMatch = strings.Join(r.Header.Values("If-Match"), ", ")

	hub, created, err := h.store.CreateOrUpdateHub(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, req.Location, &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toHubResponse(&hub))
}

// updateHub applies an ARM PATCH: only the supplied fields are overlaid onto the
// stored hub; the immutable location and computed fields are preserved. Tags are
// replaced wholesale (resource-level PATCH semantics). A PATCH on a missing hub
// is a 404.
func (h *Handler) updateHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existing, err := h.store.GetHub(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req hubRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := hubInputFromRequest(&req)
	in.IfMatch = strings.Join(r.Header.Values("If-Match"), ", ")

	hub, _, err := h.store.CreateOrUpdateHub(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, existing.Location, &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toHubResponse(&hub))
}

func (h *Handler) getHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	hub, err := h.store.GetHub(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toHubResponse(&hub))
}

func (h *Handler) deleteHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.store.DeleteHub(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listHubs(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var (
		items []driver.Hub
		err   error
	)

	if rp.ResourceGroup != "" {
		items, err = h.store.ListHubsByResourceGroup(r.Context(), rp.Subscription, rp.ResourceGroup)
	} else {
		items, err = h.store.ListHubsBySubscription(r.Context(), rp.Subscription)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := hubListResponse{Value: make([]hubResponse, 0, len(items))}
	for i := range items {
		out.Value = append(out.Value, toHubResponse(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	policies, err := h.store.ListKeys(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toKeysList(policies))
}

func (h *Handler) getKeysForKeyName(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, keyName string) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	p, err := h.store.GetKeysForKeyName(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, keyName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toPolicyWire(&p))
}

// writeErr maps a hub store error onto the ARM error envelope. A changed
// location is Azure's InvalidResourceLocation; everything else takes the shared
// cerrors mapping.
func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, driver.ErrLocationMismatch) {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonInvalidResourceLocation))
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeDeleteStatus writes the idempotent ARM DELETE result: 200 when the
// resource existed, 204 when it did not.
func writeDeleteStatus(w http.ResponseWriter, existed bool) {
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// hubTail returns the path segments after the hub name in an IoT Hub ARM URL.
// azurearm.ParsePath captures only four trailing segments, but the consumer-group
// path is deeper (eventHubEndpoints/events/ConsumerGroups/{name}), so the tail is
// recovered directly from the raw path. It anchors forward on the IotHubs/{hub}
// pair (both matched case-insensitively) so a hub or consumer group whose name
// collides with a later path segment (e.g. a group named after its hub, or a hub
// literally named "events") still resolves to the correct tail.
func hubTail(urlPath, hub string) []string {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], hubType) && strings.EqualFold(parts[i+1], hub) {
			return parts[i+2:]
		}
	}

	return nil
}

// isConsumerGroupTail reports whether tail addresses the consumer-group sub-tree
// (a list at eventHubEndpoints/events/ConsumerGroups or a named group below it).
func isConsumerGroupTail(tail []string) bool {
	if len(tail) < cgTailLen-1 || len(tail) > cgTailLen {
		return false
	}

	return strings.EqualFold(tail[0], segEventHubEndpoints) &&
		strings.EqualFold(tail[1], eventsKey) &&
		strings.EqualFold(tail[2], segConsumerGroups)
}
