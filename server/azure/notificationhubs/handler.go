// Package notificationhubs implements the Azure Notification Hubs
// (Microsoft.NotificationHubs) ARM REST API as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/notificationhubs/armnotificationhubs
// clients configured with a custom endpoint hit this handler the same way they
// hit management.azure.com, driving the shared notification driver.
//
// Azure models notifications as namespaces that contain notification hubs. The
// notification driver only exposes a flat topic space, so this handler maps:
//
//   - a namespace          → a topic keyed by the namespace name
//   - a notification hub   → a topic keyed by "{namespace}/{hub}"
//
// Namespace SKU, Shared Access authorization rules (+ ListKeys) and data-plane
// device registrations have no cross-cloud analog and are served through the
// notification driver's AzureNotificationHubs optional capability.
//
// Coverage:
//
//	PUT/GET/PATCH/DELETE .../namespaces/{ns}                               : Namespaces CRUD
//	GET            .../namespaces                                          : Namespaces List / ListAll
//	POST           .../checkNamespaceAvailability                          : Namespaces.CheckAvailability
//	PUT/GET/DELETE .../namespaces/{ns}/AuthorizationRules/{rule}           : namespace SAS rules
//	POST           .../namespaces/{ns}/AuthorizationRules/{rule}/listKeys  : namespace SAS keys
//	POST           .../namespaces/{ns}/checkNotificationHubAvailability    : NotificationHubs.CheckAvailability
//	PUT/GET/PATCH/DELETE .../namespaces/{ns}/notificationHubs/{h}          : hubs CRUD
//	PUT/GET/DELETE .../namespaces/{ns}/notificationHubs/{h}/AuthorizationRules/{rule}
//	POST           .../namespaces/{ns}/notificationHubs/{h}/AuthorizationRules/{rule}/listKeys
package notificationhubs

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const (
	providerName   = "Microsoft.NotificationHubs"
	typeNamespaces = "namespaces"
	subHubs        = "notificationHubs"
)

// Trailing-segment counts for the hub sub-resource tree, named so the routing
// table reads without bare magic numbers (mirrors the segment-count constants
// in the Cosmos handler).
const (
	segHubOneSub   = 4 // .../notificationHubs/{hub}/{debugsend|pnsCredentials|AuthorizationRules}
	segHubTwoSub   = 5 // .../notificationHubs/{hub}/AuthorizationRules/{rule}
	segHubThreeSub = 6 // .../AuthorizationRules/{rule}/{listKeys|regenerateKeys}
)

// Handler serves Microsoft.NotificationHubs ARM requests against a notification
// driver.
type Handler struct {
	notif notifdriver.Notification
}

// New returns an Azure Notification Hubs handler backed by n.
func New(n notifdriver.Notification) *Handler {
	return &Handler{notif: n}
}

// claims accepts ARM URLs targeting Microsoft.NotificationHubs namespaces and
// the subscription-scoped checkNamespaceAvailability action.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok || rp.Provider != providerName {
		return false
	}

	return strings.EqualFold(rp.ResourceType, typeNamespaces) ||
		strings.EqualFold(rp.ResourceType, typeCheckNSAvail)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, typeNamespaces, typeCheckNSAvail)
}

// ServeHTTP routes on the path segments trailing the provider.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	if strings.EqualFold(rp.ResourceType, typeCheckNSAvail) {
		h.checkNamespaceAvailability(w, r, &rp)
		return
	}

	// Segments trailing ".../namespaces": [ns, sub..., subName, action].
	seg := namespaceTail(r.URL.Path)
	h.route(w, r, &rp, seg)
}

// namespaceTail returns the path segments that follow the "namespaces"
// collection segment.
func namespaceTail(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := range parts {
		if strings.EqualFold(parts[i], typeNamespaces) {
			return parts[i+1:]
		}
	}

	return nil
}

// route dispatches on the trailing segments after ".../namespaces".
//
//nolint:cyclop,gocyclo // flat routing table over path shapes
func (h *Handler) route(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, seg []string) {
	switch {
	case len(seg) == 0:
		h.serveNamespaceCollection(w, r, rp)
	case len(seg) == 1:
		h.serveNamespace(w, r, rp)
	case !h.requireParent(w, r, rp, rp.ResourceName, rp.ResourceName):
	case len(seg) == 2 && eq(seg[1], actionCheckHubAvail):
		h.checkHubAvailability(w, r, rp)
	case len(seg) == 2 && eq(seg[1], subAuthorizationRules):
		h.listNamespaceAuthRules(w, r, rp)
	case len(seg) == 3 && eq(seg[1], subAuthorizationRules):
		h.serveNamespaceAuthRule(w, r, rp, seg[2])
	case len(seg) == 4 && eq(seg[1], subAuthorizationRules) && eq(seg[3], actionListKeys):
		h.namespaceAuthRuleKeys(w, r, rp, seg[2])
	case len(seg) == 4 && eq(seg[1], subAuthorizationRules) && eq(seg[3], actionRegenerateKeys):
		h.namespaceAuthRuleRegenerate(w, r, rp, seg[2])
	case len(seg) == 2 && eq(seg[1], subNotificationHubs):
		h.serveHubCollection(w, r, rp)
	case len(seg) == 3 && eq(seg[1], subNotificationHubs):
		h.serveHub(w, r, rp)
	case eq(seg[1], subNotificationHubs):
		h.routeHubSub(w, r, rp, seg)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "unsupported Notification Hubs path"))
	}
}

// routeHubSub dispatches hub sub-resources: debugsend, pnsCredentials and the
// AuthorizationRules tree (delegated to routeHubAuthRule).
func (h *Handler) routeHubSub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, seg []string) {
	hub := seg[2]

	if !h.requireParent(w, r, rp, hubKey(rp.ResourceName, hub), rp.ResourceName+"/"+hub) {
		return
	}

	switch {
	case len(seg) == segHubOneSub && eq(seg[3], subDebugSend):
		h.debugSend(w, r, rp, hub)
	case len(seg) == segHubOneSub && eq(seg[3], subPnsCredentials):
		h.getPnsCredentials(w, r, rp, hub)
	case eq(seg[3], subAuthorizationRules):
		h.routeHubAuthRule(w, r, rp, hub, seg)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "unsupported Notification Hubs path"))
	}
}

// routeHubAuthRule dispatches the .../notificationHubs/{hub}/AuthorizationRules
// tree: list, per-rule CRUD, listKeys and regenerateKeys.
func (h *Handler) routeHubAuthRule(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, hub string, seg []string) {
	switch {
	case len(seg) == segHubOneSub:
		h.listHubAuthRules(w, r, rp, hub)
	case len(seg) == segHubTwoSub:
		h.serveHubAuthRule(w, r, rp, hub, seg[4])
	case len(seg) == segHubThreeSub && eq(seg[5], actionListKeys):
		h.hubAuthRuleKeys(w, r, rp, hub, seg[4])
	case len(seg) == segHubThreeSub && eq(seg[5], actionRegenerateKeys):
		h.hubAuthRuleRegenerate(w, r, rp, hub, seg[4])
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "unsupported Notification Hubs path"))
	}
}

func eq(a, b string) bool { return strings.EqualFold(a, b) }

func (h *Handler) serveNamespaceCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listNamespaces(w, r, rp)
}

func (h *Handler) serveNamespace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateNamespace(w, r, rp)
	case http.MethodPatch:
		h.patchNamespace(w, r, rp)
	case http.MethodGet:
		h.getNamespace(w, r, rp)
	case http.MethodDelete:
		h.deleteNamespace(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveHubCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listHubs(w, r, rp)
}

func (h *Handler) serveHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateHub(w, r, rp)
	case http.MethodPatch:
		h.patchHub(w, r, rp)
	case http.MethodGet:
		h.getHub(w, r, rp)
	case http.MethodDelete:
		h.deleteHub(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}
