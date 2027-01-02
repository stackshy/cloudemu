package servicebus

import (
	"cmp"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func (h *Handler) serveSubCollection(w http.ResponseWriter, r *http.Request, sp sbPath, topic string) {
	list(w, r, func(s *mqdriver.AzureSubscription) any { return toSubResource(sp, topic, s) },
		func() ([]mqdriver.AzureSubscription, error) {
			return h.sb.ListSubscriptions(r.Context(), sp.ref(), topic)
		})
}

func (h *Handler) serveSubscription(w http.ResponseWriter, r *http.Request, sp sbPath, topic, name string) {
	switch r.Method {
	case http.MethodPut:
		h.createSubscription(w, r, sp, topic, name)
	case http.MethodGet:
		s, err := h.sb.GetSubscription(r.Context(), sp.ref(), topic, name)
		if err != nil {
			writeErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toSubResource(sp, topic, s))
	case http.MethodDelete:
		existed, err := h.sb.DeleteSubscription(r.Context(), sp.ref(), topic, name)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createSubscription(w http.ResponseWriter, r *http.Request, sp sbPath, topic, name string) {
	var req createSubscriptionRequest
	if !decodeBody(w, r, &req) {
		return
	}

	settings := mqdriver.AzureSubscriptionSettings(req.Properties)

	s, err := h.sb.PutSubscription(r.Context(), sp.ref(), topic, name, &settings)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toSubResource(sp, topic, s))
}

func toSubResource(sp sbPath, topic string, s *mqdriver.AzureSubscription) subscriptionResource {
	total, details := toCounts(s.Counts)

	return subscriptionResource{
		ID:   nsIDPrefix(sp) + "/topics/" + cmp.Or(s.Topic, topic) + "/subscriptions/" + s.Name,
		Name: s.Name,
		Type: providerName + "/Namespaces/Topics/Subscriptions",
		Properties: subscriptionProperties{
			subscriptionSettings: subscriptionSettings(s.Settings),
			MessageCount:         total,
			CountDetails:         details,
			CreatedAt:            s.CreatedAt,
			UpdatedAt:            s.UpdatedAt,
			AccessedAt:           s.UpdatedAt,
		},
	}
}
