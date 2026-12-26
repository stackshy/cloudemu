// Package pubsub implements the GCP Pub/Sub v1 REST API as a server.Handler.
// Real google.golang.org/api/pubsub/v1 and cloud.google.com/go/pubsub clients
// configured with a custom endpoint hit this handler the same way they hit
// pubsub.googleapis.com.
//
// Coverage:
//
//	topics       create/get/list/delete/publish, getIamPolicy/setIamPolicy/testIamPermissions,
//	             topics.subscriptions.list, topics.snapshots.list
//	subscriptions create/get/list/delete, pull/acknowledge/modifyAckDeadline/
//	             modifyPushConfig/seek, getIamPolicy/setIamPolicy/testIamPermissions
//	snapshots    create/get/list/patch/delete, getIamPolicy/setIamPolicy/testIamPermissions
//	schemas      create/get/list/delete, validate/validateMessage, commit/rollback/
//	             listRevisions/deleteRevision, getIamPolicy/setIamPolicy/testIamPermissions
//
// Topic existence and labels are backed by the portable messagequeue driver;
// Pub/Sub-native delivery (independent fan-out per subscription, publish-time
// stamping, ordering keys, snapshots, seek, IAM) is modeled in this handler
// because that behavior does not map onto the SQS-style driver.
package pubsub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	pathPrefix = "/v1/projects/"

	resTopics        = "topics"
	resSubscriptions = "subscriptions"
	resSnapshots     = "snapshots"
	resSchemas       = "schemas"

	verbGetIamPolicy       = "getIamPolicy"
	verbSetIamPolicy       = "setIamPolicy"
	verbTestIamPermissions = "testIamPermissions"

	reasonNotFound           = "NOT_FOUND"
	reasonInvalidArgument    = "INVALID_ARGUMENT"
	reasonMethodNotAllowed   = "METHOD_NOT_ALLOWED"
	reasonAlreadyExists      = "ALREADY_EXISTS"
	reasonFailedPrecondition = "FAILED_PRECONDITION"
	reasonInternal           = "INTERNAL"

	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
	// maxPublishBodyBytes leaves room for a 10 MB payload in base64.
	maxPublishBodyBytes = 16 << 20

	partsTypeOnly = 2 // /v1/projects/{p}/{type}
	partsResource = 3 // /v1/projects/{p}/{type}/{name}
	partsNested   = 4 // /v1/projects/{p}/{type}/{name}/{subtype}
)

// Matches accepts /v1/projects/{p}/{topics|subscriptions|snapshots}[...].
func (*Handler) Matches(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, pathPrefix) {
		return false
	}

	parts := splitPath(r.URL.Path)
	if len(parts) < partsTypeOnly {
		return false
	}

	t, _ := splitColon(parts[1])

	return t == resTopics || t == resSubscriptions || t == resSnapshots || t == resSchemas
}

// ServeHTTP routes by URL shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < partsTypeOnly {
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported path")
		return
	}

	project := parts[0]
	r = r.WithContext(projectctx.WithProject(r.Context(), project))
	bareType, typeAction := splitColon(parts[1])

	if bareType == resSchemas {
		h.serveSchemas(w, r, project, parts, typeAction)
		return
	}

	if len(parts) == partsTypeOnly {
		if typeAction != "" {
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
			return
		}

		h.serveCollection(w, r, project, bareType)

		return
	}

	name, action := splitColon(parts[2])

	// 4-segment nested collections: topics/{t}/subscriptions|snapshots.
	if len(parts) >= partsNested {
		sub, _ := splitColon(parts[3])
		h.serveNested(w, r, project, bareType, name, sub)

		return
	}

	switch bareType {
	case resTopics:
		h.serveTopic(w, r, project, name, action)
	case resSubscriptions:
		h.serveSubscription(w, r, project, name, action)
	case resSnapshots:
		h.serveSnapshot(w, r, project, name, action)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown resource type: "+bareType)
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, project, resType string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	switch resType {
	case resTopics:
		h.listTopics(w, r, project)
	case resSubscriptions:
		h.listSubscriptions(w, r, project)
	case resSnapshots:
		h.listSnapshots(w, r, project)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown collection type")
	}
}

// serveNested handles topics/{t}/subscriptions and topics/{t}/snapshots list.
func (h *Handler) serveNested(w http.ResponseWriter, r *http.Request, project, bareType, name, sub string) {
	if bareType != resTopics || r.Method != http.MethodGet {
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported nested path")
		return
	}

	switch sub {
	case resSubscriptions:
		h.listTopicSubscriptions(w, r, project, name)
	case resSnapshots:
		h.listTopicSnapshots(w, r, project, name)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported nested collection: "+sub)
	}
}

// ---------- Topics ----------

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
		h.createTopic(w, r, project, name)
	case http.MethodGet:
		h.getTopic(w, r, project, name)
	case http.MethodPatch:
		h.patchTopic(w, r, project, name)
	case http.MethodDelete:
		h.deleteTopic(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) createTopic(w http.ResponseWriter, r *http.Request, project, name string) {
	var body topic
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid JSON: "+err.Error())
		return
	}

	if rejectBadID(w, "topic", name) {
		return
	}

	if err := h.checkTopic(project, &body); err != nil {
		writeErr(w, err)
		return
	}

	info, err := h.mq.CreateQueue(r.Context(), mqdriver.QueueConfig{Name: name, Tags: body.Labels})
	if err != nil {
		writeErr(w, err)
		return
	}

	h.mu.Lock()
	ts := h.topicLog(h.key(r, name))
	ts.labels = copyLabels(info.Tags)
	ts.labelsSet = true
	ts.msgRetentionDuration = body.MessageRetentionDuration
	ts.schemaSettings = body.SchemaSettings
	ts.kmsKeyName = body.KmsKeyName
	ts.messageStoragePolicy = body.MessageStoragePolicy
	ts.satisfiesPzs = body.SatisfiesPzs
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, h.topicView(project, name, info.Tags))
}

func (h *Handler) getTopic(w http.ResponseWriter, r *http.Request, project, name string) {
	q, err := h.findQueueByName(r, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, h.topicView(project, q.Name, q.Tags))
}

// patchTopic applies topics.patch: only the fields named by updateMask are
// merged. Labels are the modeled updatable field.
func (h *Handler) patchTopic(w http.ResponseWriter, r *http.Request, project, name string) {
	var req updateTopicRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	q, err := h.findQueueByName(r, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	masks, err := maskFromRequest(r, req.UpdateMask, "Topic", isTopicField)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.checkTopicPatch(project, &req.Topic, masks); err != nil {
		writeErr(w, err)
		return
	}

	h.mu.Lock()
	ts := h.topicLog(h.key(r, name))

	if !ts.labelsSet {
		ts.labels = copyLabels(q.Tags)
		ts.labelsSet = true
	}

	applyTopicMask(ts, &req.Topic, masks)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, h.topicView(project, name, q.Tags))
}

// applyTopicMask merges the fields named by masks from src into the stored topic
// state. Topic fields the emulator does not model are ignored.
func applyTopicMask(ts *topicState, src *topic, masks []string) {
	for _, m := range masks {
		switch m {
		case maskLabels:
			ts.labels = copyLabels(src.Labels)
		case maskMessageRetention:
			ts.msgRetentionDuration = src.MessageRetentionDuration
		case maskSchemaSettings:
			ts.schemaSettings = src.SchemaSettings
		case maskKmsKeyName:
			ts.kmsKeyName = src.KmsKeyName
		case maskStoragePolicy:
			ts.messageStoragePolicy = src.MessageStoragePolicy
		}
	}
}

func (h *Handler) deleteTopic(w http.ResponseWriter, r *http.Request, name string) {
	q, err := h.findQueueByName(r, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.mq.DeleteQueue(r.Context(), q.URL); err != nil {
		writeErr(w, err)
		return
	}

	h.orphanSubscriptions(h.key(r, name))

	writeJSON(w, http.StatusOK, map[string]any{})
}

// orphanSubscriptions detaches the subscriptions of a deleted topic: real
// Pub/Sub reports their topic as "_deleted-topic_". The message log is kept so
// published messages can still drain, but a topic recreated under the same name
// does not reattach them. The topic's snapshots stay with those subscriptions.
func (h *Handler) orphanSubscriptions(topicKey string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	ts := h.topicLog(topicKey)
	ts.iam, ts.msgRetentionDuration, ts.schemaSettings = nil, "", nil
	end := ts.end()

	for _, sub := range h.subs {
		if sub.topic == topicKey && sub.end == nil {
			sub.end = &end
			sub.cfg.Topic = deletedTopicName
		}
	}

	for _, snap := range h.snapshots {
		if snap.topic == topicKey && snap.end == nil {
			snap.end = &end
		}
	}
}

func (h *Handler) listTopics(w http.ResponseWriter, r *http.Request, project string) {
	queues, err := h.mq.ListQueues(r.Context(), "")
	if err != nil {
		writeErr(w, err)
		return
	}

	items := make([]topic, 0, len(queues))
	for i := range queues {
		items = append(items, h.topicView(project, queues[i].Name, queues[i].Tags))
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	page, ok := pageOf(w, r, items)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listTopicsResponse{Topics: page.Items, NextPageToken: page.NextPageToken})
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

	if _, err := h.findQueueByName(r, name); err != nil {
		writeErr(w, err)
		return
	}

	if msg := validatePublish(req.Messages); msg != "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
		return
	}

	publishTime := h.now()
	out := publishResponse{MessageIDs: make([]string, 0, len(req.Messages))}
	delivery := make([]publishedMessage, 0, len(req.Messages))

	// Store every message on the topic log first, capturing its index (for
	// push auto-ack) and wire shape (for push / function delivery).
	topicKey := h.key(r, name)

	if err := h.checkSchema(project, topicKey, req.Messages); err != nil {
		writeErr(w, err)
		return
	}

	h.mu.Lock()
	ts := h.topicLog(topicKey)

	for i := range req.Messages {
		sm := storedMessage{
			body:        decodeData(req.Messages[i].Data),
			attributes:  req.Messages[i].Attributes,
			orderingKey: req.Messages[i].OrderingKey,
			publishTime: publishTime,
			depth:       headerDepth(r),
		}
		id := h.appendMessageLocked(topicKey, &sm)
		out.MessageIDs = append(out.MessageIDs, id)
		delivery = append(delivery, publishedMessage{idx: ts.end() - 1, msg: buildPubsubMessage(id, &sm)})
	}

	pushSubs := h.pushSubscribersLocked(topicKey)
	h.pruneLocked(topicKey)
	h.mu.Unlock()

	// Fan out to push endpoints and event-triggered functions outside the lock,
	// best-effort: a slow or failing target never fails the publish.
	h.dispatchPublished(r.Context(), project, name, delivery, pushSubs)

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
	return h.publishStored(ctx, project, topic, &storedMessage{body: string(data), attributes: attributes})
}

// publishStored stamps and records one message, then delivers it.
func (h *Handler) publishStored(ctx context.Context, project, topic string, sm *storedMessage) string {
	sm.publishTime = h.now()
	topicKey := h.keyFor(project, topic)

	if sm.depth == 0 {
		sm.depth = recursionguard.Depth(ctx)
	}

	h.mu.Lock()
	ts := h.topicLog(topicKey)
	id := h.appendMessageLocked(topicKey, sm)
	delivery := []publishedMessage{{idx: ts.end() - 1, msg: buildPubsubMessage(id, sm)}}
	pushSubs := h.pushSubscribersLocked(topicKey)
	h.pruneLocked(topicKey)
	h.mu.Unlock()

	h.dispatchPublished(ctx, project, topic, delivery, pushSubs)

	return id
}

// ---------- helpers ----------

func splitPath(p string) []string {
	rest := strings.TrimPrefix(p, pathPrefix)
	if rest == "" {
		return nil
	}

	return strings.Split(rest, "/")
}

// splitColon separates a "name:action" segment into its parts.
func splitColon(s string) (name, action string) {
	if i := strings.Index(s, ":"); i >= 0 {
		return s[:i], s[i+1:]
	}

	return s, ""
}

func topicName(project, name string) string {
	return "projects/" + project + "/topics/" + name
}

func subscriptionName(project, name string) string {
	return "projects/" + project + "/subscriptions/" + name
}

func snapshotName(project, name string) string {
	return "projects/" + project + "/snapshots/" + name
}

// topicView builds a topic response: name plus the effective labels (the
// handler-side override set on create/patch when present, otherwise the
// messagequeue driver's tags) and the extended fields persisted on create/patch.
func (h *Handler) topicView(project, name string, fallbackTags map[string]string) topic {
	t := topic{Name: topicName(project, name), Labels: fallbackTags}

	h.mu.RLock()
	defer h.mu.RUnlock()

	ts, ok := h.topics[h.keyFor(project, name)]
	if !ok {
		return t
	}

	if ts.labelsSet {
		t.Labels = ts.labels
	}

	t.MessageRetentionDuration = ts.msgRetentionDuration
	t.SchemaSettings = ts.schemaSettings
	t.KmsKeyName = ts.kmsKeyName
	t.MessageStoragePolicy = ts.messageStoragePolicy
	t.SatisfiesPzs = ts.satisfiesPzs

	return t
}

// maskFromRequest resolves the patch field mask, preferring the JSON body
// updateMask (Go SDK path) and falling back to the ?updateMask= query parameter
// that terraform and gcloud send. GCP field masks are comma-separated. The paths
// are returned in lowerCamelCase, whichever spelling the client used. An empty
// mask, or a path that isField does not know as a field of the resource, is
// INVALID_ARGUMENT.
func maskFromRequest(r *http.Request, bodyMask, resource string, isField func(name string) bool) ([]string, error) {
	mask := bodyMask
	if mask == "" {
		mask = r.URL.Query().Get("updateMask")
	}

	parts := strings.Split(mask, ",")
	out := make([]string, 0, len(parts))

	for _, raw := range parts {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}

		path := camelCase(raw)
		if field, _, _ := strings.Cut(path, "."); !isField(field) {
			return nil, invalidArg("Invalid update_mask provided in the Update%sRequest: '%s' is not a known %s field.",
				resource, raw, resource)
		}

		out = append(out, path)
	}

	if len(out) == 0 {
		return nil, invalidArg("updateMask must be specified and non-empty")
	}

	return out, nil
}

// camelCase converts a snake_case field path to lowerCamelCase.
func camelCase(path string) string {
	parts := strings.Split(path, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "")
}

// isTopicField reports whether name is a field of the Topic resource, modeled
// here or not.
func isTopicField(name string) bool {
	switch name {
	case maskName, maskLabels, maskMessageRetention, maskSchemaSettings, maskKmsKeyName, maskStoragePolicy,
		maskState, maskTags, maskMessageTransforms, "satisfiesPzs", "ingestionDataSourceSettings":
		return true
	}

	return false
}

func copyLabels(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}

	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}

	return dst
}

// shortName returns the trailing segment of a resource path.
func shortName(full string) string {
	if i := strings.LastIndex(full, "/"); i >= 0 {
		return full[i+1:]
	}

	return full
}

func (h *Handler) findQueueByName(r *http.Request, name string) (*mqdriver.QueueInfo, error) {
	queues, err := h.mq.ListQueues(r.Context(), "")
	if err != nil {
		return nil, err
	}

	for i := range queues {
		if queues[i].Name == name {
			return &queues[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "%s not found", name)
}

// pageOf cuts the page the request asks for out of the ordered items. On an
// invalid pageSize or pageToken it writes a 400 and returns ok false.
func pageOf[T any](w http.ResponseWriter, r *http.Request, items []T) (page pagination.Page[T], ok bool) {
	size, err := pageSize(r)
	if err != nil {
		writeErr(w, err)
		return page, false
	}

	page, err = pagination.Paginate(items, r.URL.Query().Get("pageToken"), size)
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return page, false
	}

	if page.Items == nil {
		page.Items = []T{}
	}

	return page, true
}

// pageSize reads the int32 ?pageSize. Absent and 0 both mean the default size.
func pageSize(r *http.Request) (int, error) {
	v := r.URL.Query().Get("pageSize")
	if v == "" {
		return 0, nil
	}

	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		return 0, invalidArg("Invalid value at 'page_size' (TYPE_INT32), %q", v)
	}

	if n < 0 {
		return 0, invalidArg("page_size must not be negative, got %d", n)
	}

	return int(n), nil
}

func encodeData(raw string) string {
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

// decodeData tolerates unencoded payloads: some test clients send raw JSON.
func decodeData(data string) string {
	if b, err := base64.StdEncoding.DecodeString(data); err == nil {
		return string(b)
	}

	return data
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, maxBodyBytes)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid JSON: "+err.Error())
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, msg string, details ...any) {
	gcprest.NoteError(w, reason, msg)

	body := map[string]any{
		"code":    status,
		"message": msg,
		"status":  reason,
	}
	if len(details) > 0 {
		body["details"] = details
	}

	writeJSON(w, status, map[string]any{"error": body})
}

// writeErr maps a CloudEmu canonical error to the matching GCP HTTP status and
// reason. The wire message is cerrors.Message(err): the error's human-readable
// text without the canonical code prefix (e.g. "topic x not found", not
// "NotFound: topic x not found"), matching every other cloud's wire handlers,
// which never leak the internal error-taxonomy name into the message an SDK
// surfaces to the caller.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, reasonNotFound, msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, reasonAlreadyExists, msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
	case cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusBadRequest, reasonFailedPrecondition, msg)
	default:
		writeError(w, http.StatusInternalServerError, reasonInternal, msg)
	}
}
