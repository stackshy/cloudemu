package eventhub

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

// serveConsumerGroups dispatches .../eventhubs/{eh}/consumergroups[/{cg}]. rest
// is the path after "consumergroups".
func (h *Handler) serveConsumerGroups(w http.ResponseWriter, r *http.Request, ep ehPath, eh string, rest []string) {
	switch len(rest) {
	case 0:
		h.listConsumerGroups(w, r, ep, eh)
	case 1:
		h.serveConsumerGroup(w, r, ep, eh, rest[0])
	default:
		notImplemented(w)
	}
}

func (h *Handler) serveConsumerGroup(w http.ResponseWriter, r *http.Request, ep ehPath, eh, name string) {
	switch r.Method {
	case http.MethodPut:
		h.createConsumerGroup(w, r, ep, eh, name)
	case http.MethodGet:
		h.getConsumerGroup(w, r, ep, eh, name)
	case http.MethodDelete:
		existed, err := h.hubs.DeleteConsumerGroup(r.Context(), ep.hub(eh), name)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createConsumerGroup(w http.ResponseWriter, r *http.Request, ep ehPath, eh, name string) {
	var req createConsumerGroupRequest
	if !decodeBody(w, r, &req) {
		return
	}

	cg, err := h.hubs.CreateOrUpdateConsumerGroup(r.Context(), ep.hub(eh), name, req.Properties.UserMetadata)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toConsumerGroupResource(ep, eh, cg))
}

func (h *Handler) getConsumerGroup(w http.ResponseWriter, r *http.Request, ep ehPath, eh, name string) {
	cg, err := h.hubs.GetConsumerGroup(r.Context(), ep.hub(eh), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toConsumerGroupResource(ep, eh, cg))
}

func (h *Handler) listConsumerGroups(w http.ResponseWriter, r *http.Request, ep ehPath, eh string) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	groups, err := h.hubs.ListConsumerGroups(r.Context(), ep.hub(eh))
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]any, 0, len(groups))
	for i := range groups {
		out = append(out, toConsumerGroupResource(ep, eh, &groups[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, out))
}

// hub names an event hub of the path's namespace.
func (ep ehPath) hub(name string) driver.HubRef {
	return driver.HubRef{Namespace: ep.ref(), Name: name}
}

func toConsumerGroupResource(ep ehPath, eh string, cg *driver.ConsumerGroup) consumerGroupResource {
	return consumerGroupResource{
		ID:   eventHubIDPrefix(ep, eh) + "/consumergroups/" + cg.Name,
		Name: cg.Name,
		Type: providerName + "/Namespaces/EventHubs/ConsumerGroups",
		Properties: consumerGroupProperties{
			UserMetadata: cg.UserMetadata, CreatedAt: &cg.CreatedAt, UpdatedAt: &cg.UpdatedAt,
		},
	}
}
