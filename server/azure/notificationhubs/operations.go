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

func writeUnsupported(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "resource groups are not supported by this notification driver"))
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

// topic returns the namespace or hub stored under key when it lives in the
// request's subscription and resource group, or writes why it does not.
func (h *Handler) topic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, key string) (*notifdriver.TopicInfo, bool) {
	az, ok := h.az()
	if !ok {
		writeUnsupported(w)
		return nil, false
	}

	info, err := az.GetTopicInScope(r.Context(), key, rpScope(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return nil, false
	}

	return info, true
}

// requireParent writes the refusal of the backend unless the parent of a nested
// resource exists.
func (h *Handler) requireParent(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, key string) bool {
	az, ok := h.az()
	if !ok {
		writeUnsupported(w)
		return false
	}

	if err := az.CheckParent(r.Context(), key, rpScope(rp)); err != nil {
		azurearm.WriteCErr(w, err)
		return false
	}

	return true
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

// createOrUpdateNamespace serves Namespaces.CreateOrUpdate.
func (h *Handler) createOrUpdateNamespace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body putBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if msg := namespaceRefusal(rp.ResourceName, &body); msg != "" {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, msg))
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
	if _, ok := h.topic(w, r, rp, rp.ResourceName); !ok {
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
	info, ok := h.topic(w, r, rp, rp.ResourceName)
	if !ok {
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
	az, ok := h.az()
	if !ok {
		writeUnsupported(w)
		return
	}

	_, err := az.GetTopicInScope(r.Context(), key, rpScope(rp))
	if err == nil {
		err = h.notif.DeleteTopic(r.Context(), key)
	}

	if cerrors.IsNotFound(err) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if err != nil {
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

	if _, ok := h.topic(w, r, rp, key); !ok {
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
	info, ok := h.topic(w, r, rp, hubKey(rp.ResourceName, rp.SubResourceName))
	if !ok {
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

// namespaceRefusal names why a namespace create is refused: the name is 6 to
// 50 alphanumerics and hyphens, starting with a letter and ending with an
// alphanumeric; location and sku are required; the SKU is Free, Basic or
// Standard.
func namespaceRefusal(name string, body *putBody) string {
	if len(name) < 6 || len(name) > 50 {
		return "namespace name '" + name + "' is not valid: 6 to 50 characters"
	}

	for i, c := range name {
		alpha := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		digit := c >= '0' && c <= '9'
		switch {
		case i == 0 && !alpha:
			return "namespace name '" + name + "' is not valid: start with a letter"
		case i == len(name)-1 && !alpha && !digit:
			return "namespace name '" + name + "' is not valid: end with an alphanumeric"
		case !alpha && !digit && c != '-':
			return "namespace name '" + name + "' is not valid: alphanumerics and hyphens only"
		}
	}

	if body.Location == "" {
		return "location is required"
	}

	if body.SKU == nil || body.SKU.Name == "" {
		return "sku is required"
	}

	if body.SKU.Name != "Free" && body.SKU.Name != "Basic" && body.SKU.Name != "Standard" {
		return "sku '" + body.SKU.Name + "' is not valid: Free, Basic or Standard"
	}

	return ""
}
