package notificationhubs

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// rpScope is the resource scope carried by the request path.
func rpScope(rp *azurearm.ResourcePath) scope.Scope {
	return scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}
}

// az returns the Azure-only Notification Hubs capability if the driver
// implements it.
func (h *Handler) az() (notifdriver.AzureNotificationHubs, bool) {
	az, ok := h.notif.(notifdriver.AzureNotificationHubs)
	return az, ok
}

// namespaceSKU returns the stored SKU name for a namespace, or "" when unset.
func (h *Handler) namespaceSKU(r *http.Request, namespace string) string {
	az, ok := h.az()
	if !ok {
		return ""
	}

	meta, err := az.GetNamespaceMeta(r.Context(), namespace)
	if err != nil {
		return ""
	}

	return meta.SKU
}

// --- namespaces ---

// findTopic returns the namespace or hub stored under key when it lives in the
// request's subscription and resource group.
func (h *Handler) findTopic(r *http.Request, rp *azurearm.ResourcePath, key string) (*notifdriver.TopicInfo, bool) {
	info, err := h.notif.GetTopic(r.Context(), key)
	if err != nil || outsideScope(info.Scope.Subscription, rp.Subscription) ||
		outsideScope(info.Scope.ResourceGroup, rp.ResourceGroup) {
		return nil, false
	}

	return info, true
}

// outsideScope compares a stored scope name with the requested one. A topic
// created through the portable API has no scope and is reachable from any.
func outsideScope(stored, requested string) bool {
	return stored != "" && !strings.EqualFold(stored, requested)
}

// requireParent writes ARM's ParentResourceNotFound unless the parent of a
// nested resource exists.
func (h *Handler) requireParent(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, key, name string,
) bool {
	if _, ok := h.findTopic(r, rp, key); ok {
		return true
	}

	azurearm.WriteError(w, http.StatusNotFound, "ParentResourceNotFound",
		"Can not perform requested operation on nested resource. Parent resource '"+name+"' not found.")

	return false
}

// writeNotFound writes ARM's ResourceNotFound for a namespace or a hub.
func writeNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath, typedName string) {
	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
		azurearm.ResourceNotFoundMessage(providerName+"/"+typedName, rp.ResourceGroup))
}

func writeNamespaceNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	writeNotFound(w, rp, typeNamespaces+"/"+rp.ResourceName)
}

func writeHubNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	writeNotFound(w, rp, typeNamespaces+"/"+rp.ResourceName+"/"+subHubs+"/"+rp.SubResourceName)
}

// putTopic creates the topic, or updates it when it already exists in the
// request's scope. The create goes first so two racing PUTs cannot both create.
func (h *Handler) putTopic(r *http.Request, cfg *notifdriver.TopicConfig) (*notifdriver.TopicInfo, int, error) {
	info, err := h.notif.CreateTopic(r.Context(), *cfg)
	if err == nil {
		return info, http.StatusCreated, nil
	}

	if !cerrors.IsAlreadyExists(err) {
		return nil, 0, err
	}

	// A PUT replaces the tags, so a body without them removes the stored ones.
	if cfg.Tags == nil {
		cfg.Tags = map[string]string{}
	}

	info, err = h.notif.UpdateTopic(r.Context(), *cfg)

	return info, http.StatusOK, err
}

// writePutErr maps a rejected PUT: a hub without its namespace is
// ParentResourceNotFound and a changed location is InvalidResourceLocation.
func writePutErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		azurearm.WriteParentNotFound(w, err)
	case cerrors.IsFailedPrecondition(err):
		azurearm.WriteError(w, http.StatusConflict, "InvalidResourceLocation", cerrors.Message(err))
	default:
		azurearm.WriteCErr(w, err)
	}
}

// createOrUpdateNamespace serves Namespaces.CreateOrUpdate.
func (h *Handler) createOrUpdateNamespace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body putBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	info, status, err := h.putTopic(r, &notifdriver.TopicConfig{
		Name:   rp.ResourceName,
		Tags:   body.Tags,
		Scope:  rpScope(rp),
		Region: body.Location,
	})
	if err != nil {
		writePutErr(w, err)
		return
	}

	h.storeNamespaceSKU(r, rp.ResourceName, body.SKU)
	azurearm.WriteJSON(w, status, toNamespaceJSON(rp, info, h.namespaceSKU(r, rp.ResourceName)))
}

// patchNamespace serves Namespaces.Patch (Update). Tags and SKU are the
// changeable fields; an absent one keeps its value.
func (h *Handler) patchNamespace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, ok := h.findTopic(r, rp, rp.ResourceName); !ok {
		writeNamespaceNotFound(w, rp)
		return
	}

	var body putBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	info, err := h.notif.UpdateTopic(r.Context(), notifdriver.TopicConfig{
		Name: rp.ResourceName, Tags: body.Tags, Scope: rpScope(rp),
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.storeNamespaceSKU(r, rp.ResourceName, body.SKU)
	azurearm.WriteJSON(w, http.StatusOK, toNamespaceJSON(rp, info, h.namespaceSKU(r, rp.ResourceName)))
}

// storeNamespaceSKU records the namespace SKU when supplied and supported.
func (h *Handler) storeNamespaceSKU(r *http.Request, namespace string, s *sku) {
	if s == nil || s.Name == "" {
		return
	}

	if az, ok := h.az(); ok {
		_ = az.SetNamespaceMeta(r.Context(), namespace, notifdriver.AzureNamespaceMeta{SKU: s.Name})
	}
}

func (h *Handler) getNamespace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	info, ok := h.findTopic(r, rp, rp.ResourceName)
	if !ok {
		writeNamespaceNotFound(w, rp)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toNamespaceJSON(rp, info, h.namespaceSKU(r, rp.ResourceName)))
}

// deleteNamespace removes the namespace and everything under it.
// Namespaces.BeginDelete is an LRO; 200 completes the poller on the first
// response, and 204 means there was nothing to delete.
func (h *Handler) deleteNamespace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	h.deleteTopic(w, r, rp, rp.ResourceName)
}

func (h *Handler) deleteTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, key string) {
	if _, ok := h.findTopic(r, rp, key); !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if err := h.notif.DeleteTopic(r.Context(), key); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listNamespaces(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	topics, err := h.notif.ListTopics(r.Context(), rpScope(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]namespaceJSON, 0, len(topics))
	for i := range topics {
		// Namespaces are top-level topics; hub topics carry a "/" in the key.
		if strings.Contains(topics[i].Name, hubKeySep) {
			continue
		}

		info := topics[i]
		out = append(out, toNamespaceJSON(rp, &info, h.namespaceSKU(r, info.Name)))
	}

	azurearm.WriteJSON(w, http.StatusOK, namespaceListResult{Value: out})
}

// --- notification hubs ---

func (h *Handler) createOrUpdateHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// Decode with the properties block kept raw so PNS credentials (whose shape
	// is platform-specific) round-trip verbatim for GetPnsCredentials.
	var body hubPutBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	key := hubKey(rp.ResourceName, rp.SubResourceName)

	info, status, err := h.putTopic(r, &notifdriver.TopicConfig{
		Name:        key,
		DisplayName: body.registrationTTL(),
		Tags:        body.Tags,
		Scope:       rpScope(rp),
		Region:      body.Location,
	})
	if err != nil {
		writePutErr(w, err)
		return
	}

	h.storePnsCredentials(r, key, body.Properties)
	azurearm.WriteJSON(w, status, toHubJSON(rp, info))
}

// patchHub serves NotificationHubs.Patch (Update). An absent field keeps its
// value.
func (h *Handler) patchHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	key := hubKey(rp.ResourceName, rp.SubResourceName)

	if _, ok := h.findTopic(r, rp, key); !ok {
		writeHubNotFound(w, rp)
		return
	}

	// The 2017-04-01 API makes this body optional; without one nothing changes.
	var body hubPutBody
	if r.ContentLength != 0 && !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	info, err := h.notif.UpdateTopic(r.Context(), notifdriver.TopicConfig{
		Name: key, DisplayName: body.registrationTTL(), Tags: body.Tags, Scope: rpScope(rp),
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.storePnsCredentials(r, key, body.Properties)
	azurearm.WriteJSON(w, http.StatusOK, toHubJSON(rp, info))
}

func (h *Handler) getHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	info, ok := h.findTopic(r, rp, hubKey(rp.ResourceName, rp.SubResourceName))
	if !ok {
		writeHubNotFound(w, rp)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toHubJSON(rp, info))
}

func (h *Handler) deleteHub(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	h.deleteTopic(w, r, rp, hubKey(rp.ResourceName, rp.SubResourceName))
}

func (h *Handler) listHubs(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	topics, err := h.notif.ListTopics(r.Context(), rpScope(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	prefix := hubKey(rp.ResourceName, "")

	out := make([]hubJSON, 0, len(topics))

	for i := range topics {
		if len(topics[i].Name) > len(prefix) && strings.EqualFold(topics[i].Name[:len(prefix)], prefix) {
			out = append(out, toHubJSON(rp, &topics[i]))
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, hubListResult{Value: out})
}

// checkHubAvailability serves NotificationHubs.CheckNotificationHubAvailability:
// a hub name is unique within its namespace.
func (h *Handler) checkHubAvailability(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	h.checkAvailability(w, r, func(name string) string { return hubKey(rp.ResourceName, name) })
}

// checkNamespaceAvailability serves Namespaces.CheckAvailability: a namespace
// name is unique across every subscription.
func (h *Handler) checkNamespaceAvailability(w http.ResponseWriter, r *http.Request, _ *azurearm.ResourcePath) {
	h.checkAvailability(w, r, func(name string) string { return name })
}

func (h *Handler) checkAvailability(w http.ResponseWriter, r *http.Request, key func(name string) string) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body checkAvailabilityBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	_, err := h.notif.GetTopic(r.Context(), key(body.Name))

	azurearm.WriteJSON(w, http.StatusOK, checkAvailabilityResult{
		Name:         body.Name,
		IsAvailiable: err != nil,
	})
}
