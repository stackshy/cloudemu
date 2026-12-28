package eventgrid

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// createOrUpdateTopic maps Topics.CreateOrUpdate onto the eventbus driver:
// create when absent, otherwise apply the request's mutable fields (tags) via
// UpdateEventBus, per ARM PUT semantics, so the caller's changes are never
// silently discarded.
func (h *Handler) createOrUpdateTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body topicJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := ebdriver.EventBusConfig{
		Name:                rp.ResourceName,
		Tags:                tagsFromPtr(body.Tags),
		Scope:               scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup},
		Region:              body.Location,
		InputSchema:         inputSchemaFromBody(&body),
		PublicNetworkAccess: publicNetworkAccessFromBody(&body),
		DisableLocalAuth:    new(bool),
	}

	// A PUT without the property turns local auth on again.
	if body.Properties != nil {
		*cfg.DisableLocalAuth = body.Properties.DisableLocalAuth
	}

	if _, err := h.bus.GetEventBus(r.Context(), rp.ResourceName); err == nil {
		info, uerr := h.bus.UpdateEventBus(r.Context(), cfg)
		if uerr != nil {
			azurearm.WriteCErr(w, uerr)
			return
		}
		// The armeventgrid SDK accepts only 201 for Topics.CreateOrUpdate,
		// so the update path answers 201 as well.
		azurearm.WriteJSON(w, http.StatusCreated, toTopicJSON(rp, info))
		return
	}

	info, err := h.bus.CreateEventBus(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// 201 Created with a terminal provisioningState completes the SDK's LRO
	// poller on the first response.
	azurearm.WriteJSON(w, http.StatusCreated, toTopicJSON(rp, info))
}

// inputSchemaFromBody reads the caller's requested InputSchema off a Topics
// CreateOrUpdate request body. CreateEventBus falls back to the real default
// (EventGridSchema) when this is empty; UpdateEventBus never sets it, so an
// update request's value is intentionally ignored: Event Grid does not allow
// changing a topic's input schema after creation.
func inputSchemaFromBody(body *topicJSON) string {
	if body.Properties == nil {
		return ""
	}

	return body.Properties.InputSchema
}

// publicNetworkAccessFromBody reads the caller's requested PublicNetworkAccess
// off a Topics CreateOrUpdate request body. CreateEventBus falls back to the
// real default (Enabled) when this is empty.
func publicNetworkAccessFromBody(body *topicJSON) string {
	if body.Properties == nil {
		return ""
	}

	return body.Properties.PublicNetworkAccess
}

// topicUpdateJSON is the Topics.Update (PATCH) request body: mutable tags plus
// mutable properties (publicNetworkAccess, disableLocalAuth). Identity and input schema are not
// changeable here, mirroring real Event Grid.
type topicUpdateJSON struct {
	Tags       map[string]*string `json:"tags,omitempty"`
	Properties *struct {
		PublicNetworkAccess string `json:"publicNetworkAccess,omitempty"`
		DisableLocalAuth    *bool  `json:"disableLocalAuth,omitempty"`
	} `json:"properties,omitempty"`
}

// updateTopic maps Topics.Update (PATCH) onto UpdateEventBus for the mutable
// publicNetworkAccess, and, separately, onto the EventGridTopicTags
// capability for tags: a resource-level tag PATCH replaces the tag set
// wholesale (matching real Azure and every other resource's Update in this
// codebase, e.g. cosmosaccount, images), a caller who omits tags entirely
// leaves the existing set untouched, and a caller who supplies an explicit
// empty tags object wipes it. Tags are routed around UpdateEventBus's
// cfg.Tags != nil gate on purpose: tagsFromPtr collapses an empty-but-present
// map to nil, which that gate cannot tell apart from "tags omitted", so
// funneling the wipe through cfg.Tags would silently no-op it (the bug this
// fixes). body.Tags being non-nil (checked before tagsFromPtr) is what
// distinguishes present-and-empty from absent. Returns the updated topic
// (200).
func (h *Handler) updateTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body topicUpdateJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := ebdriver.EventBusConfig{
		Name:                rp.ResourceName,
		PublicNetworkAccess: updatePublicNetworkAccess(&body),
	}

	if body.Properties != nil {
		cfg.DisableLocalAuth = body.Properties.DisableLocalAuth
	}

	info, uerr := h.bus.UpdateEventBus(r.Context(), cfg)
	if uerr != nil {
		azurearm.WriteCErr(w, uerr)
		return
	}

	if body.Tags != nil && h.tagWriter != nil {
		info, uerr = h.tagWriter.SetEventBusTags(r.Context(), rp.ResourceName, tagsFromPtr(body.Tags))
		if uerr != nil {
			azurearm.WriteCErr(w, uerr)
			return
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, toTopicJSON(rp, info))
}

// updatePublicNetworkAccess pulls the mutable publicNetworkAccess off a PATCH
// body, empty when the caller omitted properties (UpdateEventBus then leaves it
// unchanged).
func updatePublicNetworkAccess(body *topicUpdateJSON) string {
	if body.Properties == nil {
		return ""
	}

	return body.Properties.PublicNetworkAccess
}

// tagsPatch returns the tags of a PATCH body: nil when the body has no tags,
// which leaves them as they are, and otherwise the set that replaces them, empty
// for "tags": {}.
func tagsPatch(tags map[string]*string) map[string]string {
	if tags == nil {
		return nil
	}

	out := tagsFromPtr(tags)
	if out == nil {
		out = map[string]string{}
	}

	return out
}

func (h *Handler) getTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	info, err := h.bus.GetEventBus(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toTopicJSON(rp, info))
}

// deleteTopic removes the topic. Delete is idempotent, matching real ARM and
// every other delete path in this package (deleteDomain, deleteSystemTopic,
// deleteDomainTopic, deleteScopedEventSubscription,
// deleteSystemTopicSubscription): deleting an already-absent topic still
// succeeds rather than surfacing the driver's NotFound. Topics.Delete is an
// LRO in the SDK whose polling accepts 202/204; returning 204 with no body
// completes the poller on the first response.
func (h *Handler) deleteTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if err := h.bus.DeleteEventBus(r.Context(), rp.ResourceName); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listTopics(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	infos, err := h.bus.ListEventBuses(r.Context(),
		scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]topicJSON, 0, len(infos))
	for i := range infos {
		out = append(out, toTopicJSON(rp, &infos[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, topicListResult{Value: out})
}
