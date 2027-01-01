package pubsub

import (
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ---------- Subscriptions ----------

func (h *Handler) serveSubscription(w http.ResponseWriter, r *http.Request, name, action string) {
	if h.serveSubscriptionVerb(w, r, name, action) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createSubscription(w, r, name)
	case http.MethodGet:
		h.getSubscription(w, r, name)
	case http.MethodPatch:
		h.patchSubscription(w, r, name)
	case http.MethodDelete:
		h.deleteSubscription(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

// serveSubscriptionVerb dispatches the :verb sub-resource actions, returning
// true when it handled the request.
func (h *Handler) serveSubscriptionVerb(w http.ResponseWriter, r *http.Request, name, action string) bool {
	switch action {
	case "pull":
		h.pull(w, r, name)
	case "acknowledge":
		h.acknowledge(w, r, name)
	case "modifyAckDeadline":
		h.modifyAckDeadline(w, r, name)
	case "modifyPushConfig":
		h.modifyPushConfig(w, r, name)
	case "seek":
		h.seek(w, r, name)
	case "detach":
		h.detachSubscription(w, r, name)
	case verbGetIamPolicy, verbSetIamPolicy, verbTestIamPermissions:
		h.serveIam(w, r, resSubscriptions, name, action)
	default:
		return false
	}

	return true
}

func (h *Handler) createSubscription(w http.ResponseWriter, r *http.Request, name string) {
	var body subscription
	if !decodeJSON(w, r, &body) {
		return
	}

	sub, err := h.ps.CreateSubscription(r.Context(), name, body.settings())
	writeSubscription(w, sub, err)
}

// patchSubscription applies subscriptions.patch: only the fields named by
// updateMask are merged.
func (h *Handler) patchSubscription(w http.ResponseWriter, r *http.Request, name string) {
	var req updateSubscriptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	mask := maskFromRequest(r, req.UpdateMask)
	if req.Subscription.Name != "" &&
		req.Subscription.Name != subscriptionName(scope.ProjectOr(r.Context(), h.defaultProject), name) &&
		slices.ContainsFunc(mask, func(p string) bool { return strings.TrimSpace(p) == "name" }) {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, `field "name" is immutable and cannot be updated`)
		return
	}

	sub, err := h.ps.UpdateSubscription(r.Context(), name, req.Subscription.settings(), mask)
	writeSubscription(w, sub, err)
}

func (h *Handler) getSubscription(w http.ResponseWriter, r *http.Request, name string) {
	sub, err := h.ps.GetSubscription(r.Context(), name)
	writeSubscription(w, sub, err)
}

func (h *Handler) deleteSubscription(w http.ResponseWriter, r *http.Request, name string) {
	writeEmpty(w, h.ps.DeleteSubscription(r.Context(), name))
}

// detachSubscription applies subscriptions.detach. The body is empty, as the
// real DetachSubscriptionResponse is.
func (h *Handler) detachSubscription(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	writeEmpty(w, h.ps.DetachSubscription(r.Context(), name))
}

func (h *Handler) modifyPushConfig(w http.ResponseWriter, r *http.Request, name string) {
	var req modifyPushConfigRequest
	if !decodePost(w, r, &req) {
		return
	}

	writeEmpty(w, h.ps.ModifyPushConfig(r.Context(), name, req.PushConfig))
}

func (h *Handler) listSubscriptions(w http.ResponseWriter, r *http.Request) {
	subs, err := h.ps.ListSubscriptions(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	page, ok := listPage(w, r, subs, toSubscription, func(s *subscription) string { return s.Name })
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSubscriptionsResponse{Subscriptions: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) listTopicSubscriptions(w http.ResponseWriter, r *http.Request, topicShort string) {
	subs, err := h.ps.ListTopicSubscriptions(r.Context(), topicShort)
	if err != nil {
		writeErr(w, err)
		return
	}

	names := make([]string, 0, len(subs))
	for i := range subs {
		names = append(names, subscriptionName(subs[i].Project, subs[i].Name))
	}

	sz, ok := pageSizeOrErr(w, r)
	if !ok {
		return
	}

	page, err := pagination.KeyedPage(names, func(n string) []string { return []string{n} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), sz)
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return
	}

	writeJSON(w, http.StatusOK, listTopicSubscriptionsResponse{Subscriptions: page.Items, NextPageToken: page.NextPageToken})
}

func writeSubscription(w http.ResponseWriter, sub *mqdriver.PubSubSubscription, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toSubscription(sub))
}

func writeEmpty(w http.ResponseWriter, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func toSubscription(sub *mqdriver.PubSubSubscription) subscription {
	s := &sub.Settings

	return subscription{
		Name:                          subscriptionName(sub.Project, sub.Name),
		Topic:                         s.Topic,
		PushConfig:                    s.PushConfig,
		BigqueryConfig:                s.BigQueryConfig,
		CloudStorageConfig:            s.CloudStorageConfig,
		BigtableConfig:                s.BigtableConfig,
		AckDeadlineSeconds:            s.AckDeadlineSeconds,
		RetainAckedMessages:           s.RetainAckedMessages,
		MessageRetentionDuration:      s.MessageRetentionDuration,
		Labels:                        s.Labels,
		EnableMessageOrdering:         s.EnableMessageOrdering,
		ExpirationPolicy:              (*expirationPolicy)(s.ExpirationPolicy),
		Filter:                        s.Filter,
		DeadLetterPolicy:              (*deadLetterPolicy)(s.DeadLetterPolicy),
		RetryPolicy:                   (*retryPolicy)(s.RetryPolicy),
		Detached:                      s.Detached,
		EnableExactlyOnceDelivery:     s.EnableExactlyOnceDelivery,
		State:                         sub.State,
		TopicMessageRetentionDuration: sub.TopicMessageRetentionDuration,
	}
}

// settings are the writable fields of a request body.
func (s *subscription) settings() *mqdriver.PubSubSubscriptionSettings {
	return &mqdriver.PubSubSubscriptionSettings{
		Topic:                     s.Topic,
		Labels:                    s.Labels,
		AckDeadlineSeconds:        s.AckDeadlineSeconds,
		MessageRetentionDuration:  s.MessageRetentionDuration,
		RetainAckedMessages:       s.RetainAckedMessages,
		EnableMessageOrdering:     s.EnableMessageOrdering,
		EnableExactlyOnceDelivery: s.EnableExactlyOnceDelivery,
		Detached:                  s.Detached,
		Filter:                    s.Filter,
		ExpirationPolicy:          (*mqdriver.PubSubExpirationPolicy)(s.ExpirationPolicy),
		DeadLetterPolicy:          (*mqdriver.PubSubDeadLetterPolicy)(s.DeadLetterPolicy),
		RetryPolicy:               (*mqdriver.PubSubRetryPolicy)(s.RetryPolicy),
		PushConfig:                s.PushConfig,
		BigQueryConfig:            s.BigqueryConfig,
		CloudStorageConfig:        s.CloudStorageConfig,
		BigtableConfig:            s.BigtableConfig,
	}
}
