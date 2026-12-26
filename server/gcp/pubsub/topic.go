package pubsub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func (h *Handler) serveTopic(w http.ResponseWriter, r *http.Request, project, name, action string) {
	switch action {
	case "publish":
		h.publish(w, r, project, name)
		return
	case verbGetIamPolicy, verbSetIamPolicy, verbTestIamPermissions:
		h.serveIam(w, r, resTopics, name, action)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createTopic(w, r, name)
	case http.MethodGet:
		h.getTopic(w, r, name)
	case http.MethodPatch:
		h.patchTopic(w, r, name)
	case http.MethodDelete:
		h.deleteTopic(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) createTopic(w http.ResponseWriter, r *http.Request, name string) {
	var body topic
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid JSON: "+err.Error())
		return
	}

	t, err := h.ps.CreateTopic(r.Context(), name, body.settings())
	writeTopic(w, t, err)
}

func (h *Handler) getTopic(w http.ResponseWriter, r *http.Request, name string) {
	t, err := h.ps.GetTopic(r.Context(), name)
	writeTopic(w, t, err)
}

// patchTopic applies topics.patch: only the fields named by updateMask are
// merged.
func (h *Handler) patchTopic(w http.ResponseWriter, r *http.Request, name string) {
	var req updateTopicRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	t, err := h.ps.UpdateTopic(r.Context(), name, req.Topic.settings(), maskFromRequest(r, req.UpdateMask))
	writeTopic(w, t, err)
}

func (h *Handler) deleteTopic(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.ps.DeleteTopic(r.Context(), name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listTopics(w http.ResponseWriter, r *http.Request) {
	topics, err := h.ps.ListTopics(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	page, ok := listPage(w, r, topics, toTopic, func(t *topic) string { return t.Name })
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listTopicsResponse{Topics: page.Items, NextPageToken: page.NextPageToken})
}

// listPage converts found to its wire form and returns the page r asks for,
// sorted by name. It writes the error and reports false for a bad token.
func listPage[T, W any](
	w http.ResponseWriter, r *http.Request, found []T, toWire func(*T) W, name func(*W) string,
) (pagination.Page[W], bool) {
	items := make([]W, 0, len(found))
	for i := range found {
		items = append(items, toWire(&found[i]))
	}

	page, err := pagination.PaginateSorted(items, func(a, b W) bool { return name(&a) < name(&b) },
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return page, false
	}

	return page, true
}

func (h *Handler) publish(w http.ResponseWriter, r *http.Request, project, name string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	var req publishRequest
	if !decodeJSONLimit(w, r, &req, maxPublishBodyBytes) {
		return
	}

	if _, err := h.ps.GetTopic(r.Context(), name); err != nil {
		writeErr(w, err)
		return
	}

	if msg := validatePublish(req.Messages); msg != "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
		return
	}

	msgs := make([]mqdriver.PubSubMessage, 0, len(req.Messages))
	for i := range req.Messages {
		msgs = append(msgs, mqdriver.PubSubMessage{
			Data:        decodeData(req.Messages[i].Data),
			Attributes:  req.Messages[i].Attributes,
			OrderingKey: req.Messages[i].OrderingKey,
			Depth:       headerDepth(r),
		})
	}

	added, err := h.ps.PublishMessages(r.Context(), name, msgs)
	if err != nil {
		writeErr(w, err)
		return
	}

	// Fan out to push endpoints and event-triggered functions best-effort: a
	// slow or failing target never fails the publish.
	h.DeliverAdded(r.Context(), project, name, &added)

	out := publishResponse{MessageIDs: make([]string, 0, len(added.Messages))}
	for i := range added.Messages {
		out.MessageIDs = append(out.MessageIDs, added.Messages[i].ID)
	}

	writeJSON(w, http.StatusOK, out)
}

// PublishMessage publishes one message to a topic programmatically, mirroring
// the publish() HTTP path: the message is appended to the topic log and fanned
// out to push endpoints and event-triggered functions. It backs cross-service
// publishers (e.g. a Cloud Monitoring pubsub notification channel) that publish
// without an HTTP request. Best-effort: it returns the assigned message id and
// never fails the caller.
func (h *Handler) PublishMessage(
	ctx context.Context, project, topic string, data []byte, attributes map[string]string,
) string {
	return h.publishStored(ctx, project, topic, &mqdriver.PubSubMessage{Data: string(data), Attributes: attributes})
}

// publishStored records one message without the checks of a client publish,
// then delivers it.
func (h *Handler) publishStored(ctx context.Context, project, topic string, msg *mqdriver.PubSubMessage) string {
	if msg.Depth == 0 {
		msg.Depth = recursionguard.Depth(ctx)
	}

	if project == "" {
		project = h.defaultProject
	}

	added := h.ps.AppendMessages(project, topic, []mqdriver.PubSubMessage{*msg})
	h.DeliverAdded(ctx, project, topic, &added)

	return added.Messages[0].ID
}

// DeliverAdded delivers messages just added to a topic's log to its push
// subscriptions, triggers and functions.
func (h *Handler) DeliverAdded(ctx context.Context, project, topic string, added *mqdriver.PubSubTopicLog) {
	delivery := make([]publishedMessage, 0, len(added.Messages))
	for i := range added.Messages {
		delivery = append(delivery, publishedMessage{idx: added.Base + i, msg: buildPubsubMessage(&added.Messages[i])})
	}

	targets := h.ps.PushTargets(project, topic, added.Base)
	h.ps.PruneTopicLog(project, topic)

	h.dispatchPublished(ctx, project, topic, delivery, targets)
}

func writeTopic(w http.ResponseWriter, t *mqdriver.PubSubTopic, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toTopic(t))
}

func toTopic(t *mqdriver.PubSubTopic) topic {
	return topic{
		Name:                     topicName(t.Project, t.Name),
		Labels:                   t.Settings.Labels,
		MessageRetentionDuration: t.Settings.MessageRetentionDuration,
		SchemaSettings:           (*schemaSettings)(t.Settings.SchemaSettings),
		KmsKeyName:               t.Settings.KMSKeyName,
		MessageStoragePolicy:     t.Settings.MessageStoragePolicy,
		SatisfiesPzs:             t.Settings.SatisfiesPZS,
	}
}

func (t *topic) settings() *mqdriver.PubSubTopicSettings {
	return &mqdriver.PubSubTopicSettings{
		Labels:                   t.Labels,
		MessageRetentionDuration: t.MessageRetentionDuration,
		SchemaSettings:           (*mqdriver.PubSubSchemaSettings)(t.SchemaSettings),
		KMSKeyName:               t.KmsKeyName,
		MessageStoragePolicy:     t.MessageStoragePolicy,
		SatisfiesPZS:             t.SatisfiesPzs,
	}
}

// topicExists reports a NotFound error unless the project has the topic.
func (h *Handler) topicExists(ctx context.Context, project, name string) error {
	_, err := h.ps.GetTopic(scope.WithProject(ctx, project), name)

	return err
}
