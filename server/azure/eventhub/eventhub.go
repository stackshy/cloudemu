package eventhub

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

// serveEventHubTree dispatches the eventhubs / consumergroups / authorizationRules
// subtree. segs starts at the "eventhubs" segment.
func (h *Handler) serveEventHubTree(w http.ResponseWriter, r *http.Request, ep ehPath) {
	switch {
	case len(ep.segs) == 1:
		h.listEventHubs(w, r, ep)
	case len(ep.segs) == namePairLen:
		h.serveEventHub(w, r, ep, ep.segs[1])
	default:
		h.serveEventHubSub(w, r, ep)
	}
}

// serveEventHubSub handles the consumergroups and event-hub-scoped
// authorizationRules subtrees. Entered only with at least 3 segments
// (eventhubs/{eh}/{sub}...).
func (h *Handler) serveEventHubSub(w http.ResponseWriter, r *http.Request, ep ehPath) {
	eh := ep.segs[1]

	switch {
	case eq(ep.segs[2], segConsumerGroups):
		h.serveConsumerGroups(w, r, ep, eh, ep.segs[3:])
	case eq(ep.segs[2], segAuthRules):
		h.authRuleDispatch(w, r, ep.segs[3:], eventHubRules(ep, eh))
	default:
		notImplemented(w)
	}
}

func (h *Handler) serveEventHub(w http.ResponseWriter, r *http.Request, ep ehPath, name string) {
	switch r.Method {
	case http.MethodPut:
		h.createEventHub(w, r, ep, name)
	case http.MethodGet:
		h.getEventHub(w, r, ep, name)
	case http.MethodDelete:
		existed, err := h.hubs.DeleteEventHub(r.Context(), ep.ref(), name)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createEventHub(w http.ResponseWriter, r *http.Request, ep ehPath, name string) {
	var req createEventHubRequest
	if !decodeBody(w, r, &req) {
		return
	}

	hub, err := h.hubs.CreateOrUpdateEventHub(r.Context(), ep.ref(), name, driver.HubInput{
		PartitionCount:         req.Properties.PartitionCount,
		MessageRetentionInDays: req.Properties.MessageRetentionInDays,
		Status:                 req.Properties.Status,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toEventHubResource(ep, hub))
}

func (h *Handler) getEventHub(w http.ResponseWriter, r *http.Request, ep ehPath, name string) {
	hub, err := h.hubs.GetEventHub(r.Context(), ep.ref(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toEventHubResource(ep, hub))
}

func (h *Handler) listEventHubs(w http.ResponseWriter, r *http.Request, ep ehPath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	hubs, err := h.hubs.ListEventHubs(r.Context(), ep.ref())
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]any, 0, len(hubs))
	for i := range hubs {
		out = append(out, toEventHubResource(ep, &hubs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, out))
}

func toEventHubResource(ep ehPath, hub *driver.Hub) eventHubResource {
	return eventHubResource{
		ID:   eventHubIDPrefix(ep, hub.Name),
		Name: hub.Name,
		Type: providerName + "/Namespaces/EventHubs",
		Properties: eventHubProperties{
			PartitionCount:         &hub.PartitionCount,
			MessageRetentionInDays: &hub.MessageRetentionInDays,
			Status:                 hub.Status,
			PartitionIDs:           hub.PartitionIDs,
			CreatedAt:              &hub.CreatedAt,
			UpdatedAt:              &hub.UpdatedAt,
		},
	}
}

// eventHubIDPrefix is the full ARM id of an event hub under ep's namespace.
func eventHubIDPrefix(ep ehPath, name string) string {
	return nsIDPrefix(ep) + "/eventhubs/" + name
}

// nsIDPrefix is the full ARM id of ep's namespace.
func nsIDPrefix(ep ehPath) string {
	return azurearm.BuildResourceID(ep.sub, ep.rg, providerName, resourceType, ep.namespace)
}
