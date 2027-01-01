package eventgrid

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// serveSystemTopicSubscription routes
// .../systemTopics/{t}/eventSubscriptions[/{name}].
func (h *Handler) serveSystemTopicSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if action := eventSubActionOf(rp); action != "" {
		sub, err := h.grid.GetSystemTopicSubscription(r.Context(), gridRef(rp), rp.SubResourceName)
		h.serveGridSubAction(w, r, action, sub, err)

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

		h.listSystemTopicSubscriptions(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateSystemTopicSubscription(w, r, rp)
	case http.MethodGet:
		h.getSystemTopicSubscription(w, r, rp)
	case http.MethodDelete:
		h.deleteSystemTopicSubscription(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// systemTopicSubscriptionJSON builds the ARM EventSubscription element for a
// subscription stored under a system topic, stamping the read-only topic id and
// provisioning state onto the round-tripped properties.
func systemTopicSubscriptionJSON(rp *azurearm.ResourcePath, props json.RawMessage) eventSubscriptionJSON {
	id := systemTopicID(rp) + "/" + subEventSubscriptions + "/" + rp.SubResourceName

	return eventSubscriptionJSON{
		ID:         id,
		Name:       rp.SubResourceName,
		Type:       systemTopicSubscriptionType,
		Properties: enrichSubscriptionProperties(props, systemTopicID(rp)),
	}
}

func (h *Handler) createOrUpdateSystemTopicSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body struct {
		Properties json.RawMessage `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	sub := ebdriver.EventGridSubscription{Name: rp.SubResourceName, Properties: body.Properties}
	if err := h.grid.PutSystemTopicSubscription(r.Context(), gridRef(rp), sub); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusCreated, systemTopicSubscriptionJSON(rp, body.Properties))
}

func (h *Handler) getSystemTopicSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	sub, err := h.grid.GetSystemTopicSubscription(r.Context(), gridRef(rp), rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, systemTopicSubscriptionJSON(rp, sub.Properties))
}

func (h *Handler) deleteSystemTopicSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.grid.DeleteSystemTopicSubscription(r.Context(), gridRef(rp), rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// The SDK's BeginDelete LRO completes on a 200 first response.
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listSystemTopicSubscriptions(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	subs, err := h.grid.ListSystemTopicSubscriptions(r.Context(), gridRef(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]eventSubscriptionJSON, 0, len(subs))

	for i := range subs {
		scoped := *rp
		scoped.SubResourceName = subs[i].Name
		out = append(out, systemTopicSubscriptionJSON(&scoped, subs[i].Properties))
	}

	azurearm.WriteJSON(w, http.StatusOK, eventSubscriptionListResult{Value: out})
}
