package servicebus

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// serveTopicTree dispatches the topics / subscriptions / rules subtree. The
// segments after the namespace name select the depth.
func (h *Handler) serveTopicTree(w http.ResponseWriter, r *http.Request, sp sbPath) {
	switch len(sp.segs) {
	case depthTopics:
		h.serveTopicCollection(w, r, sp)
	case depthTopic:
		h.serveTopic(w, r, sp, sp.segs[1])
	default:
		h.serveSubtree(w, r, sp)
	}
}

// serveSubtree handles the subscriptions (and deeper) portion of the tree; it
// is entered only when there are at least depthSubColl segments.
func (h *Handler) serveSubtree(w http.ResponseWriter, r *http.Request, sp sbPath) {
	segs := sp.segs
	if segs[1] == "" {
		notImplemented(w)
		return
	}

	if eq(segs[2], segAuthRules) {
		h.authRuleDispatch(w, r, segs[3:], &authTarget{
			scope:    mqdriver.AzureAuthorizationScope{Namespace: sp.ref(), Topic: segs[1]},
			idPrefix: nsIDPrefix(sp) + "/topics/" + segs[1],
			nsPrefix: nsIDPrefix(sp),
			typeStr:  providerName + "/Namespaces/Topics/AuthorizationRules",
		})

		return
	}

	if !eq(segs[2], segSubs) {
		notImplemented(w)
		return
	}

	switch len(segs) {
	case depthSubColl:
		h.serveSubCollection(w, r, sp, segs[1])
	case depthSub:
		h.serveSubscription(w, r, sp, segs[1], segs[3])
	default:
		h.serveRuleSubtree(w, r, sp)
	}
}

// serveRuleSubtree handles the rules portion of the tree.
func (h *Handler) serveRuleSubtree(w http.ResponseWriter, r *http.Request, sp sbPath) {
	segs := sp.segs
	if len(segs) > depthRule || !eq(segs[4], segRules) {
		notImplemented(w)
		return
	}

	switch len(segs) {
	case depthRuleColl:
		h.serveRuleCollection(w, r, sp, segs[1], segs[3])
	case depthRule:
		h.serveRule(w, r, sp, segs[1], segs[3], segs[5])
	default:
		notImplemented(w)
	}
}

func notImplemented(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "unsupported path"))
}

func (h *Handler) serveTopicCollection(w http.ResponseWriter, r *http.Request, sp sbPath) {
	list(w, r, func(t *mqdriver.AzureTopic) any { return toTopicResource(sp, t) }, func() ([]mqdriver.AzureTopic, error) {
		return h.sb.ListTopics(r.Context(), sp.ref())
	})
}

func (h *Handler) serveTopic(w http.ResponseWriter, r *http.Request, sp sbPath, name string) {
	switch r.Method {
	case http.MethodPut:
		h.createTopic(w, r, sp, name)
	case http.MethodGet:
		t, err := h.sb.GetTopic(r.Context(), sp.ref(), name)
		if err != nil {
			writeErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toTopicResource(sp, t))
	case http.MethodDelete:
		existed, err := h.sb.DeleteTopic(r.Context(), sp.ref(), name)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createTopic(w http.ResponseWriter, r *http.Request, sp sbPath, name string) {
	var req createTopicRequest
	if !decodeBody(w, r, &req) {
		return
	}

	settings := mqdriver.AzureTopicSettings(req.Properties)

	t, err := h.sb.PutTopic(r.Context(), sp.ref(), name, &settings)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toTopicResource(sp, t))
}

func toTopicResource(sp sbPath, t *mqdriver.AzureTopic) topicResource {
	return topicResource{
		ID:   nsIDPrefix(sp) + "/topics/" + t.Name,
		Name: t.Name,
		Type: providerName + "/Namespaces/Topics",
		Properties: topicProperties{
			topicSettings:     topicSettings(t.Settings),
			SubscriptionCount: t.SubscriptionCount,
			CountDetails:      &countDetails{},
			CreatedAt:         t.CreatedAt,
			UpdatedAt:         t.UpdatedAt,
			AccessedAt:        t.UpdatedAt,
		},
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return false
	}

	return true
}

func eq(a, b string) bool { return strings.EqualFold(a, b) }
