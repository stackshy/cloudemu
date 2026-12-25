package eventgrid

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	rmEventPrefix      = "Microsoft.Resources.Resource"
	rmEventDataVersion = "2"
	rmProvider         = "Microsoft.Resources"
	verbWrite          = "write"
	verbDelete         = "delete"
	verbAction         = "action"
	segResourceGroups  = "resourceGroups"
)

// scopedRuleName names an extension subscription's rule on its delivery bus. The
// full extension id keeps it unique even when several scopes share a bus.
func scopedRuleName(rec *scopedSubRecord) string {
	return strings.ToLower(rec.scope) + "/" + rec.name
}

// registerScopedSubscription registers rec as a delivery rule on its scope's
// bus. Best-effort, like system topic subscriptions.
func (h *Handler) registerScopedSubscription(rec *scopedSubRecord) {
	if h.sysDelivery == nil {
		return
	}

	bus := systemTopicBusName(rec.scope)
	h.sysDelivery.EnsureSystemDeliveryBus(bus)
	_ = h.sysDelivery.PutSystemDeliveryRule(bus, scopedRuleName(rec), string(rec.properties))
}

// unregisterScopedSubscription removes rec's delivery rule.
func (h *Handler) unregisterScopedSubscription(rec *scopedSubRecord) {
	if h.sysDelivery == nil {
		return
	}

	_ = h.sysDelivery.DeleteSystemDeliveryRule(systemTopicBusName(rec.scope), scopedRuleName(rec))
}

// idAtOrUnder reports whether id is root or nested under it, case-insensitively.
func idAtOrUnder(id, root string) bool {
	id = strings.ToLower(strings.TrimRight(id, "/"))
	root = strings.ToLower(strings.TrimRight(root, "/"))

	return id == root || strings.HasPrefix(id, root+"/")
}

// EvictTree drops the extension event subscriptions attached to id or to a
// resource nested under it. The server calls it after a successful delete, so
// deleting a storage account removes the event subscriptions on it, as in
// Azure.
func (h *Handler) EvictTree(id string) {
	h.mu.Lock()

	var dropped []*scopedSubRecord

	for k, rec := range h.scopedSubs {
		if !idAtOrUnder(rec.scope, id) {
			continue
		}

		delete(h.scopedSubs, k)

		dropped = append(dropped, rec)
	}

	h.mu.Unlock()

	for _, rec := range dropped {
		h.unregisterScopedSubscription(rec)
	}
}

// armWrite is a successful ARM write, described the way a Resource Manager
// event reports it.
type armWrite struct {
	subscription, resourceGroup string
	resourceURI, provider, op   string
	verb                        string
}

// parseARMWrite derives the resource and operation of an ARM write from its
// method and path. A POST is an action on the resource named before its last
// segment. It reports false for a path outside a subscription.
func parseARMWrite(method, path string) (armWrite, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || !strings.EqualFold(parts[0], segSubscriptions) || parts[1] == "" {
		return armWrite{}, false
	}

	w := armWrite{subscription: parts[1], verb: verbWrite}

	switch method {
	case http.MethodDelete:
		w.verb = verbDelete
	case http.MethodPost:
		w.verb = parts[len(parts)-1] + "/" + verbAction
		parts = parts[:len(parts)-1]
	}

	if len(parts) >= 4 && strings.EqualFold(parts[2], segResourceGroups) {
		w.resourceGroup = parts[3]
	}

	w.resourceURI = "/" + strings.Join(parts, "/")

	ok := w.setOperation(parts)

	return w, ok
}

// setOperation fills provider and op from the resource path parts (the
// segments of the resource URI) and reports whether they name a resource.
func (w *armWrite) setOperation(parts []string) bool {
	last := lastProvidersIndex(parts)
	if last < 0 {
		w.provider = rmProvider
		w.op = rmProvider + "/subscriptions/" + segResourceGroups + "/" + w.verb

		return w.resourceGroup != "" && len(parts) == 4
	}

	w.provider = parts[last+1]

	types := make([]string, 0, len(parts))
	for i := last + 2; i < len(parts); i += 2 {
		types = append(types, parts[i])
	}

	w.op = w.provider + "/" + strings.Join(types, "/") + "/" + w.verb

	return len(types) > 0
}

// lastProvidersIndex returns the index of the last "providers" segment that
// is followed by a namespace, or -1.
func lastProvidersIndex(parts []string) int {
	for i := len(parts) - 2; i >= 2; i-- {
		if parts[i] == segProviders {
			return i
		}
	}

	return -1
}

// eventTypeOf returns the Resource Manager success event type for a verb.
func eventTypeOf(verb string) string {
	switch verb {
	case verbWrite:
		return rmEventPrefix + "WriteSuccess"
	case verbDelete:
		return rmEventPrefix + "DeleteSuccess"
	default:
		return rmEventPrefix + "ActionSuccess"
	}
}

// ObserveResourceWrite publishes the Resource Manager event for a successful
// ARM write to the subscription scope and, for a resource in a group, the
// resource group scope, where extension subscriptions and Microsoft.Resources
// system topics at those scopes pick it up. Delivery runs in the background so
// a slow webhook never holds up the ARM response; nothing is published when no
// subscription listens.
func (h *Handler) ObserveResourceWrite(r *http.Request) {
	w, ok := parseARMWrite(r.Method, r.URL.Path)
	if !ok || h.sysDelivery == nil {
		return
	}

	scopes := []string{"/subscriptions/" + w.subscription}
	if w.resourceGroup != "" {
		scopes = append(scopes, scopes[0]+"/"+segResourceGroups+"/"+w.resourceGroup)
	}

	scopes = h.listeningScopes(scopes)
	if len(scopes) == 0 {
		return
	}

	data, err := json.Marshal(rmEventData(r, &w))
	if err != nil {
		return
	}

	events := make([]ebdriver.Event, 0, len(scopes))

	for _, scope := range scopes {
		events = append(events, ebdriver.Event{
			ID:          idgen.UUID(),
			Source:      scope,
			DetailType:  eventTypeOf(w.verb),
			Detail:      string(data),
			EventBus:    systemTopicBusName(scope),
			Subject:     w.resourceURI,
			DataVersion: rmEventDataVersion,
			Topic:       scope,
		})
	}

	ctx := recursionguard.WithDepth(context.Background(), recursionguard.Depth(withDeliveryDepth(r)))

	// The provider delivers in the background, as Event Grid does, so the ARM
	// write that raised the events is not held up by their subscribers.
	if h.background != nil {
		h.background.PublishInBackground(ctx, events)

		return
	}

	_, _ = h.bus.PutEvents(ctx, events)
}

// backgroundPublisher publishes events after the caller has returned, on
// work the provider owns and stops on reset and shutdown.
type backgroundPublisher interface {
	PublishInBackground(ctx context.Context, events []ebdriver.Event)
}

// listeningScopes returns the scopes among candidates that have an extension
// subscription or a system topic sourced on them.
func (h *Handler) listeningScopes(candidates []string) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var out []string

	for _, scope := range candidates {
		if h.scopeHasListenerLocked(scope) {
			out = append(out, scope)
		}
	}

	return out
}

func (h *Handler) scopeHasListenerLocked(scope string) bool {
	for _, rec := range h.scopedSubs {
		if strings.EqualFold(strings.TrimRight(rec.scope, "/"), scope) {
			return true
		}
	}

	for _, rec := range h.systemTopics {
		if strings.EqualFold(strings.TrimRight(rec.source, "/"), scope) && len(rec.subscriptions) > 0 {
			return true
		}
	}

	return false
}

// rmEventData is the data payload of a Resource Manager event.
func rmEventData(r *http.Request, w *armWrite) map[string]any {
	correlation := r.Header.Get("X-Ms-Correlation-Request-Id")
	if correlation == "" {
		correlation = idgen.UUID()
	}

	return map[string]any{
		"authorization": map[string]any{"scope": w.resourceURI, "action": w.op},
		"claims":        map[string]any{},
		"correlationId": correlation,
		"httpRequest": map[string]any{
			"clientRequestId": r.Header.Get("X-Ms-Client-Request-Id"),
			"clientIpAddress": clientIP(r),
			"method":          r.Method,
			"url":             r.URL.String(),
		},
		"resourceProvider": w.provider,
		"resourceUri":      w.resourceURI,
		"operationName":    w.op,
		"status":           "Succeeded",
		"subscriptionId":   w.subscription,
		"tenantId":         "",
	}
}

func clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}

	return host
}
