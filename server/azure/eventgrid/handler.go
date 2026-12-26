// Package eventgrid implements the Azure Event Grid
// (Microsoft.EventGrid/topics) ARM REST API as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2
// clients configured with a custom endpoint hit this handler the same way they
// hit management.azure.com, driving the shared eventbus driver.
//
// Event Grid topics map onto the eventbus driver's event buses: a topic is an
// event bus keyed by its user-assigned name. Event subscriptions map onto the
// driver's rules (the raw ARM properties round-trip verbatim), and the
// data-plane publish endpoint is served separately by PublishHandler.
//
// This handler claims Microsoft.EventGrid/topics only; it is disjoint from
// every other Azure ARM provider, so registration order relative to them is
// unconstrained. It must register before the permissive BlobStorage fallback.
//
// Coverage:
//
//	PUT/GET/DELETE .../topics/{t}                           : Topics CRUD (LRO, completes inline)
//	PATCH          .../topics/{t}                           : Topics.Update (replace tags + mutable properties)
//	GET            .../topics                               : Topics.ListBySubscription / ListByResourceGroup
//	POST           .../topics/{t}/listKeys                  : Topics.ListSharedAccessKeys
//	POST           .../topics/{t}/regenerateKey            : Topics.RegenerateKey
//	PUT/GET/DELETE .../topics/{t}/eventSubscriptions/{s}    : TopicEventSubscriptions CRUD
//	GET            .../topics/{t}/eventSubscriptions        : TopicEventSubscriptions.List
//	PUT/GET/DELETE .../domains/{d}/topics/{t}               : DomainTopics CRUD
//	GET            .../domains/{d}/topics                   : DomainTopics.ListByDomain
//	PUT/GET/DELETE {scope}/.../eventSubscriptions/{s}      : EventSubscriptions CRUD (subscription/RG/resource scope)
//	GET            {scope}/.../eventSubscriptions          : EventSubscriptions List (ByResource / Global{BySub,ByRG})
package eventgrid

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	providerName     = "Microsoft.EventGrid"
	typeTopics       = "topics"
	typeSystemTopics = "systemTopics"
	typeDomains      = "domains"
)

// Handler serves Microsoft.EventGrid ARM requests. Topics and their event
// subscriptions are event buses and rules of the portable driver.
type Handler struct {
	bus ebdriver.EventBus
	// grid serves the Event Grid resources with no event bus behind them, the
	// topic keys and the Resource Manager events. It is nil when bus lacks them;
	// the requests that need it then answer 501.
	grid ebdriver.EventGrid
	// tagWriter is the optional tag-write capability of bus (the Azure
	// eventgrid.Mock provides it; nil for backends that don't). updateTopic uses
	// it to apply an explicit "tags:{}" wipe that UpdateEventBus's cfg.Tags
	// nil-gate cannot distinguish from "tags omitted."
	tagWriter eventBusTagWriter
	// namespaces is the optional Event Grid namespace (v2) capability of bus
	// (the Azure eventgrid.Mock provides it).
	namespaces namespaceBackend

	// router is the full ARM router, used to confirm that the resource an
	// extension-scope event subscription or a system topic source names exists.
	// Nil (no check) until SetRouter.
	router http.Handler
}

// New returns an Azure Event Grid handler backed by b.
func New(b ebdriver.EventBus) *Handler {
	h := &Handler{bus: b}

	if g, ok := b.(ebdriver.EventGrid); ok {
		h.grid = g
	}

	if tw, ok := b.(eventBusTagWriter); ok {
		h.tagWriter = tw
	}

	if nb, ok := b.(namespaceBackend); ok {
		h.namespaces = nb
	}

	return h
}

// SetRouter installs the ARM router the handler reads other resources through.
func (h *Handler) SetRouter(router http.Handler) {
	h.router = router
}

// writeIfResourceMissing answers 404 ResourceNotFound and returns true when id
// names a resource the server does not have.
func (h *Handler) writeIfResourceMissing(w http.ResponseWriter, r *http.Request, id string) bool {
	identity, group, missing := azurearm.ResourceMissing(r, h.router, id)
	if missing {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", azurearm.ResourceNotFoundMessage(identity, group))
	}

	return missing
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts ARM URLs targeting Microsoft.EventGrid topics, systemTopics,
// and domains. Disjoint from every other Azure ARM provider, so registration
// order is unconstrained. Registered before the BlobStorage fallback.
func (*Handler) claims(r *http.Request) bool {
	// Scope-bound event subscriptions are an extension resource that can hang
	// off any scope (subscription, resource group, or an arbitrary resource of
	// a different provider), so the outer provider in the path is not
	// necessarily Microsoft.EventGrid. Claim them by the trailing marker.
	if _, ok := parseScopedEventSubscription(r.URL.Path); ok {
		return true
	}

	if isTopicTypesPath(r.URL.Path) {
		return true
	}

	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	if rp.Provider != providerName {
		return false
	}

	switch rp.ResourceType {
	case typeTopics, typeSystemTopics, typeDomains, typeNamespaces:
		return true
	default:
		return false
	}
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims,
		typeTopics,
		typeSystemTopics,
		typeDomains,
		typeNamespaces,
		subEventSubscriptions,
		"topicTypes",
	)
}

// ServeHTTP routes on the parsed path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Scope-bound / extension-form event subscriptions are recognized ahead of
	// the topic-oriented parse: their path carries an extra
	// providers/Microsoft.EventGrid segment that azurearm.ParsePath cannot model.
	if sp, ok := parseScopedEventSubscription(r.URL.Path); ok {
		h.serveScopedEventSubscription(w, r, &sp)
		return
	}

	if isTopicTypesPath(r.URL.Path) {
		serveTopicTypes(w, r)
		return
	}

	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	switch rp.ResourceType {
	case typeSystemTopics:
		if h.requireGrid(w) {
			h.serveSystemTopics(w, r, &rp)
		}

		return
	case typeDomains:
		if h.requireGrid(w) {
			h.serveDomains(w, r, &rp)
		}

		return
	case typeNamespaces:
		h.serveNamespaces(w, r, &rp)
		return
	}

	// Collection list: no topic name (subscription- or RG-scoped list).
	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listTopics(w, r, &rp)

		return
	}

	h.serveTopicResource(w, r, &rp)
}

// serveTopicResource routes a named topic and its sub-resources.
func (h *Handler) serveTopicResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch rp.SubResource {
	case actionListKeys:
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w)
			return
		}

		if h.requireGrid(w) {
			h.listTopicKeys(w, r, rp)
		}
	case subActionRegenerateKey:
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w)
			return
		}

		if h.requireGrid(w) {
			h.regenerateTopicKey(w, r, rp)
		}
	case subEventSubscriptions:
		h.serveEventSubscription(w, r, rp)
	case "":
		h.serveTopic(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "unsupported Event Grid topic sub-resource")
	}
}

func (h *Handler) serveTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateTopic(w, r, rp)
	case http.MethodPatch:
		h.updateTopic(w, r, rp)
	case http.MethodGet:
		h.getTopic(w, r, rp)
	case http.MethodDelete:
		h.deleteTopic(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveEventSubscription routes .../topics/{t}/eventSubscriptions[/{name}].
func (h *Handler) serveEventSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if action := eventSubActionOf(rp); action != "" {
		h.serveTopicSubAction(w, r, rp, action)
		return
	}

	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listEventSubscriptions(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateEventSubscription(w, r, rp)
	case http.MethodPatch:
		h.updateEventSubscription(w, r, rp)
	case http.MethodGet:
		h.getEventSubscription(w, r, rp)
	case http.MethodDelete:
		h.deleteEventSubscription(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// requireGrid answers 501 and returns false when the event bus has no Event Grid
// support.
func (h *Handler) requireGrid(w http.ResponseWriter) bool {
	if h.grid == nil {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "the event bus has no Event Grid support"))
	}

	return h.grid != nil
}

// gridRef names the resource an ARM path addresses.
func gridRef(rp *azurearm.ResourcePath) ebdriver.EventGridRef {
	return ebdriver.EventGridRef{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Name: rp.ResourceName}
}

// PurgeResourceGroup deletes everything in subscription/resourceGroup, so a
// resource group delete cascades into it.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	if h.grid == nil {
		return nil
	}

	return h.grid.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}
