package eventgrid

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// scopedSubscriptionResourceType is the ARM type of an event subscription
	// created as an extension resource on a non-topic scope.
	scopedSubscriptionResourceType = "Microsoft.EventGrid/eventSubscriptions"
	segProviders                   = "providers"
	segSubscriptions               = "subscriptions"
)

// scopedSubPath is a parsed scope-bound event subscription URL of the form
// {scope}/providers/Microsoft.EventGrid/eventSubscriptions[/{name}], where
// {scope} is a subscription, resource group, or an arbitrary resource id.
type scopedSubPath struct {
	scope         string // full ARM scope, leading slash, no trailing marker
	name          string // subscription name; empty for a list request
	subscription  string
	resourceGroup string
	topicName     string // set only when {scope} is a Microsoft.EventGrid topic
	action        string // getFullUrl or getDeliveryAttributes; empty otherwise
}

// scopedSubMarker returns the index of the "providers" segment of the trailing
// providers/Microsoft.EventGrid/eventSubscriptions marker, or -1 when absent.
// The scan runs back-to-front so the last (extension) marker wins even when the
// scope itself is a Microsoft.EventGrid resource.
func scopedSubMarker(parts []string) int {
	for i := len(parts) - 3; i >= 0; i-- {
		if parts[i] == segProviders && parts[i+1] == providerName && parts[i+2] == subEventSubscriptions {
			return i
		}
	}

	return -1
}

// parseScopedEventSubscription recognizes a scope-bound event subscription path.
// azurearm.ParsePath cannot model it because the nested provider segment pushes
// the real name past the fields it tracks.
func parseScopedEventSubscription(path string) (scopedSubPath, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")

	i := scopedSubMarker(parts)
	if i < 0 {
		return scopedSubPath{}, false
	}

	scopeSegs := parts[:i]
	if len(scopeSegs) < 2 || scopeSegs[0] != segSubscriptions {
		return scopedSubPath{}, false
	}

	// The name, if present, is the single segment right after the marker. The
	// only deeper shape is one known POST action on a named subscription.
	sp := scopedSubPath{scope: "/" + strings.Join(scopeSegs, "/")}

	switch {
	case len(parts) == i+5 && isEventSubAction(parts[i+4]):
		sp.action = parts[i+4]
	case len(parts) > i+4:
		return scopedSubPath{}, false
	}

	if len(parts) > i+3 {
		sp.name = parts[i+3]
	}

	parseScopeContainers(scopeSegs, &sp)

	return sp, true
}

// parseScopeContainers pulls the subscription, resource group, and (when the
// scope is an Event Grid topic) the topic name out of the scope segments.
func parseScopeContainers(segs []string, sp *scopedSubPath) {
	if len(segs) >= 2 && segs[0] == segSubscriptions {
		sp.subscription = segs[1]
	}

	if len(segs) >= 4 && strings.EqualFold(segs[2], "resourceGroups") {
		sp.resourceGroup = segs[3]
	}

	n := len(segs)
	if n >= 4 && segs[n-4] == segProviders && segs[n-3] == providerName && segs[n-2] == typeTopics {
		sp.topicName = segs[n-1]
	}
}

// serveScopedEventSubscription handles CRUD + list for scope-bound event
// subscriptions.
func (h *Handler) serveScopedEventSubscription(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	// A topic-scoped extension form is the same resource as the direct
	// .../topics/{t}/eventSubscriptions/{n} form, so route it through the
	// eventbus driver to unify with direct-form subs and share delivery.
	if sp.topicName != "" {
		rp := &azurearm.ResourcePath{
			Subscription:      sp.subscription,
			ResourceGroup:     sp.resourceGroup,
			Provider:          providerName,
			ResourceType:      typeTopics,
			ResourceName:      sp.topicName,
			SubResource:       subEventSubscriptions,
			SubResourceName:   sp.name,
			SubResourceAction: sp.action,
		}
		h.serveEventSubscription(w, withExtensionForm(r), rp)

		return
	}

	if !h.requireGrid(w) {
		return
	}

	if sp.action != "" {
		h.serveScopedSubAction(w, r, sp)
		return
	}

	if sp.name == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listScopedEventSubscriptions(w, r, sp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putScopedEventSubscription(w, r, sp)
	case http.MethodPatch:
		h.patchScopedEventSubscription(w, r, sp)
	case http.MethodGet:
		h.getScopedEventSubscription(w, r, sp)
	case http.MethodDelete:
		h.deleteScopedEventSubscription(w, r, sp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) putScopedEventSubscription(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	var body struct {
		Properties json.RawMessage `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if isResourceScoped(sp.scope) && h.writeIfResourceMissing(w, r, sp.scope) {
		return
	}

	sub := ebdriver.EventGridSubscription{Name: sp.name, Properties: body.Properties}
	out, err := h.grid.PutScopedSubscription(r.Context(), sp.scope, sub)
	writeScopedSub(w, http.StatusCreated, out, err)
}

// writeScopedSub answers with sub, or with the error of the call that returned
// it.
func writeScopedSub(w http.ResponseWriter, status int, sub *ebdriver.EventGridScopedSubscription, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, status, toScopedSubJSON(sub))
}

// serveScopedSubAction answers a POST action on a scope-bound event
// subscription.
func (h *Handler) serveScopedSubAction(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	var sub *ebdriver.EventGridSubscription

	got, err := h.grid.GetScopedSubscription(r.Context(), sp.scope, sp.name)
	if err == nil {
		sub = &ebdriver.EventGridSubscription{Name: got.Name, Properties: got.Properties}
	}

	serveGridSubAction(w, r, sp.action, sub, err)
}

// patchScopedEventSubscription serves EventSubscriptions.Update (PATCH): the
// supplied properties replace the stored ones, and those the caller left out
// stay.
func (h *Handler) patchScopedEventSubscription(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	var patch json.RawMessage
	if !azurearm.DecodeJSON(w, r, &patch) {
		return
	}

	// The armeventgrid EventSubscriptions Update LRO poller accepts only 201;
	// the enriched terminal provisioningState completes it inline.
	out, err := h.grid.UpdateScopedSubscription(r.Context(), sp.scope, sp.name, patch)
	writeScopedSub(w, http.StatusCreated, out, err)
}

func (h *Handler) getScopedEventSubscription(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	out, err := h.grid.GetScopedSubscription(r.Context(), sp.scope, sp.name)
	writeScopedSub(w, http.StatusOK, out, err)
}

// deleteScopedEventSubscription removes the subscription. Delete is idempotent:
// a missing subscription returns 204, matching ARM (the SDK BeginDelete LRO
// accepts 200/202/204).
func (h *Handler) deleteScopedEventSubscription(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	existed, err := h.grid.DeleteScopedSubscription(r.Context(), sp.scope, sp.name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listScopedEventSubscriptions(w http.ResponseWriter, r *http.Request, sp *scopedSubPath) {
	subs, err := h.grid.ListScopedSubscriptions(r.Context(), sp.scope)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]eventSubscriptionJSON, 0, len(subs))
	for i := range subs {
		out = append(out, toScopedSubJSON(&subs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, eventSubscriptionListResult{Value: out})
}

// EvictTree drops the extension event subscriptions attached to id or to a
// resource nested under it. The server calls it after a successful delete, so
// deleting a storage account removes the event subscriptions on it, as in
// Azure.
func (h *Handler) EvictTree(id string) {
	if h.grid != nil {
		_ = h.grid.DeleteScopedSubscriptionsUnder(context.Background(), id)
	}
}

// MoveTree moves the event subscriptions scoped on a resource that moved to
// another resource group, or on anything nested under it, along with it. Azure
// moves an event subscription with the resource it is scoped on, so it answers
// at the resource's new id and is gone from the old one.
func (h *Handler) MoveTree(mv scope.Move) {
	if h.grid != nil {
		_ = h.grid.MoveScopedSubscriptions(context.Background(), mv)
	}
}

// isResourceScoped reports whether id is a regional resource-extension scope
// (e.g. .../providers/Microsoft.Storage/storageAccounts/acct1) rather than a
// global subscription (/subscriptions/{s}) or resource-group
// (/subscriptions/{s}/resourceGroups/{rg}) scope.
func isResourceScoped(id string) bool {
	return strings.Contains(id, "/providers/")
}

func toScopedSubJSON(sub *ebdriver.EventGridScopedSubscription) eventSubscriptionJSON {
	return eventSubscriptionJSON{
		ID:         sub.Scope + "/providers/" + providerName + "/" + subEventSubscriptions + "/" + sub.Name,
		Name:       sub.Name,
		Type:       scopedSubscriptionResourceType,
		Properties: enrichSubscriptionProperties(sub.Properties, sub.Scope),
	}
}
