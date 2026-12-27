package pubsub

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/pubsubrules"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// ---------- Subscriptions ----------

func (h *Handler) serveSubscription(w http.ResponseWriter, r *http.Request, project, name, action string) {
	if h.serveSubscriptionVerb(w, r, name, action) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createSubscription(w, r, project, name)
	case http.MethodGet:
		h.getSubscription(w, project, name)
	case http.MethodPatch:
		h.patchSubscription(w, r, project, name)
	case http.MethodDelete:
		h.deleteSubscription(w, project, name)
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

func (h *Handler) createSubscription(w http.ResponseWriter, r *http.Request, project, name string) {
	var body subscription
	if !decodeJSON(w, r, &body) {
		return
	}

	if body.Topic == "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "topic must be specified")
		return
	}

	if rejectBadID(w, "subscription", name) {
		return
	}

	if err := h.checkDelivery(&body); err != nil {
		writeErr(w, err)
		return
	}

	// The topic may live in another project: a full topic name resolves there.
	topicShort := shortName(body.Topic)

	topicProject := projectctx.FromPath(body.Topic)
	if topicProject == "" {
		topicProject = project
	}

	topicReq := r.WithContext(projectctx.WithProject(r.Context(), topicProject))
	if _, err := h.findQueueByName(topicReq, topicShort); err != nil {
		writeErr(w, err)
		return
	}

	if body.AckDeadlineSeconds == 0 {
		body.AckDeadlineSeconds = defaultAckDeadlineSeconds
	} else if !validAckDeadline(body.AckDeadlineSeconds) {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, ackDeadlineRangeMsg)
		return
	}

	applySubscriptionDefaults(&body)

	if err := h.checkSubscription(project, &body); err != nil {
		writeErr(w, err)
		return
	}

	filter, err := parseFilter(body.Filter)
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid filter: "+cerrors.Message(err))
		return
	}

	cfg := body
	cfg.Name = subscriptionName(project, name)
	cfg.Topic = topicName(topicProject, topicShort)

	key := h.key(r, name)

	h.mu.Lock()
	if _, exists := h.subs[key]; exists {
		h.mu.Unlock()
		writeError(w, http.StatusConflict, reasonAlreadyExists, "subscription "+name+" already exists")

		return
	}

	h.newSub(key, h.keyFor(topicProject, topicShort), &cfg, filter)
	cfg = h.subViewLocked(h.subs[key])
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, cfg)
}

// defaultExpirationPolicyJSON is the expirationPolicy Pub/Sub assigns a
// subscription created without one: a 31-day ttl.
const defaultExpirationPolicyJSON = `{"ttl":"` + defaultExpirationTTL + `"}`

// applySubscriptionDefaults fills in the server-assigned fields real Pub/Sub
// returns for a subscription created with only its required fields, so a create
// that omits them round-trips the same values on Get/List (the top Terraform
// drift source). An explicitly-provided expirationPolicy, including an empty
// one ({} = never expire), is left untouched.
func applySubscriptionDefaults(s *subscription) {
	if s.MessageRetentionDuration == "" {
		s.MessageRetentionDuration = defaultMessageRetentionDuration
	}

	if len(s.ExpirationPolicy) == 0 {
		s.ExpirationPolicy = []byte(defaultExpirationPolicyJSON)
	}

	s.State = subscriptionStateActive
}

// patchSubscription applies subscriptions.patch: it merges only the fields named
// by updateMask into the stored config.
func (h *Handler) patchSubscription(w http.ResponseWriter, r *http.Request, project, name string) {
	var req updateSubscriptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	masks, err := h.maskFromRequest(r, req.UpdateMask, "Subscription")
	if err != nil {
		writeErr(w, err)
		return
	}

	// The URL is bound to subscription.name, so a body without a name has this one.
	if req.Subscription.Name == "" {
		req.Subscription.Name = subscriptionName(project, name)
	}

	cfg, err := h.updateSubscription(r, name, &req.Subscription, masks)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, cfg)
}

// updateSubscription applies the masked fields to a copy, validates the result
// and only then stores it.
func (h *Handler) updateSubscription(r *http.Request, name string, src *subscription, masks []string) (subscription, error) {
	key := h.key(r, name)

	h.mu.RLock()
	sub, ok := h.subs[key]

	var next subscription
	if ok {
		next = sub.cfg
	}
	h.mu.RUnlock()

	if !ok {
		return next, cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
	}

	if err := h.mergeSubscription(&next, src, masks); err != nil {
		return next, err
	}

	// A dead letter topic deleted since it was set must not block other updates.
	checked := next
	if !slices.Contains(masks, "deadLetterPolicy") {
		checked.DeadLetterPolicy = nil
	}

	if err := h.checkSubscription(projectctx.ProjectOr(r.Context(), h.defaultProject), &checked); err != nil {
		return next, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if sub, ok = h.subs[key]; !ok {
		return next, cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
	}

	// The subscription may have changed since the check above.
	next = sub.cfg
	if err := h.mergeSubscription(&next, src, masks); err != nil {
		return next, err
	}

	sub.cfg = next

	return h.subViewLocked(sub), nil
}

// subViewLocked is the subscription as reported, including the output-only
// topicMessageRetentionDuration. The caller holds h.mu.
func (h *Handler) subViewLocked(s *subState) subscription {
	cfg := s.cfg
	if ts, ok := h.topics[s.topic]; ok && s.end == nil {
		cfg.TopicMessageRetentionDuration = ts.msgRetentionDuration
	}

	return cfg
}

// mergeSubscription merges the masked fields of src into dst, unless one is
// fixed and would change, and checks the delivery configs of the result.
func (h *Handler) mergeSubscription(dst, src *subscription, masks []string) error {
	current, requested := gcpSubscription(dst), gcpSubscription(src)
	if err := h.rules().CheckSubscriptionUpdate(masks, &current, &requested); err != nil {
		return err
	}

	if err := applySubMask(dst, src, masks); err != nil {
		return err
	}

	return h.checkDelivery(dst)
}

// gcpExtras is the backend's own store of schemas and snapshots.
func (h *Handler) gcpExtras() (mqdriver.GCPExtras, error) {
	x, ok := h.mq.(mqdriver.GCPExtras)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "the message queue backend has no Pub/Sub schemas or snapshots")
	}

	return x, nil
}

// rules are the backend's rules of topics and subscriptions, or the same ones
// from pubsubrules for a backend that exposes only the MessageQueue driver.
func (h *Handler) rules() mqdriver.GCPRules {
	if x, ok := h.mq.(mqdriver.GCPRules); ok {
		return x
	}

	return pubsubrules.Rules{}
}

// checkDelivery refuses a cfg with delivery configs that exclude each other.
func (h *Handler) checkDelivery(cfg *subscription) error {
	return h.rules().CheckDelivery(gcpSubscription(cfg))
}

// checkPull refuses a pull from the subscription called name when it cannot be
// pulled. sub is nil when there is none.
func (h *Handler) checkPull(name string, sub *subState) error {
	if sub == nil {
		return h.rules().CheckPull(name, nil)
	}

	facts := gcpSubscription(&sub.cfg)

	return h.rules().CheckPull(name, &facts)
}

func gcpSubscription(cfg *subscription) mqdriver.GCPSubscription {
	return mqdriver.GCPSubscription{
		Name:                  cfg.Name,
		Topic:                 cfg.Topic,
		Filter:                cfg.Filter,
		EnableMessageOrdering: cfg.EnableMessageOrdering,
		Detached:              cfg.Detached,
		DeliveryConfigs:       deliveryConfigCount(cfg),
	}
}

// applySubMask merges the masked fields of src into dst. Fixed fields, and
// subscription fields the emulator does not model, are ignored.
func applySubMask(dst, src *subscription, masks []string) error {
	setters := subMaskSetters()

	for _, m := range masks {
		if m == maskAckDeadline && !validAckDeadline(src.AckDeadlineSeconds) {
			return cerrors.New(cerrors.InvalidArgument, ackDeadlineRangeMsg)
		}

		if set, ok := setters[m]; ok {
			set(dst, src)
		}
	}

	return nil
}

const (
	minAckDeadlineSeconds = 10
	maxAckDeadlineSeconds = 600
	ackDeadlineRangeMsg   = "ackDeadlineSeconds must be between 10 and 600"
)

// validAckDeadline reports whether s is within Pub/Sub's allowed ack-deadline
// range (10..600 seconds inclusive).
func validAckDeadline(s int) bool {
	return s >= minAckDeadlineSeconds && s <= maxAckDeadlineSeconds
}

// subMaskSetters maps a subscriptions.patch field-mask path to the merge that
// copies that one field from the request into the stored config.
func subMaskSetters() map[string]func(dst, src *subscription) {
	return map[string]func(dst, src *subscription){
		maskAckDeadline:       func(d, s *subscription) { d.AckDeadlineSeconds = s.AckDeadlineSeconds },
		"retryPolicy":         func(d, s *subscription) { d.RetryPolicy = s.RetryPolicy },
		"deadLetterPolicy":    func(d, s *subscription) { d.DeadLetterPolicy = s.DeadLetterPolicy },
		"pushConfig":          func(d, s *subscription) { d.PushConfig = s.PushConfig },
		"bigqueryConfig":      func(d, s *subscription) { d.BigqueryConfig = s.BigqueryConfig },
		"cloudStorageConfig":  func(d, s *subscription) { d.CloudStorageConfig = s.CloudStorageConfig },
		"bigtableConfig":      func(d, s *subscription) { d.BigtableConfig = s.BigtableConfig },
		maskLabels:            func(d, s *subscription) { d.Labels = s.Labels },
		maskMessageRetention:  func(d, s *subscription) { d.MessageRetentionDuration = s.MessageRetentionDuration },
		"expirationPolicy":    func(d, s *subscription) { d.ExpirationPolicy = s.ExpirationPolicy },
		"retainAckedMessages": func(d, s *subscription) { d.RetainAckedMessages = s.RetainAckedMessages },
		"enableExactlyOnceDelivery": func(d, s *subscription) {
			d.EnableExactlyOnceDelivery = s.EnableExactlyOnceDelivery
		},
	}
}

func (h *Handler) getSubscription(w http.ResponseWriter, project, name string) {
	h.mu.RLock()
	var cfg subscription

	meta, ok := h.subs[h.keyFor(project, name)]
	if ok {
		cfg = h.subViewLocked(meta)
	}
	h.mu.RUnlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "subscription "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, cfg)
}

func (h *Handler) deleteSubscription(w http.ResponseWriter, project, name string) {
	key := h.keyFor(project, name)

	h.mu.Lock()
	_, ok := h.subs[key]
	delete(h.subs, key)
	h.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "subscription "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

// detachSubscription applies subscriptions.detach: it marks the subscription
// detached (it stops receiving messages) and returns an empty body, matching the
// real DetachSubscriptionResponse.
func (h *Handler) detachSubscription(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	h.mu.Lock()
	sub, ok := h.subs[h.key(r, name)]

	if ok {
		sub.cfg.Detached = true
	}
	h.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "subscription "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listSubscriptions(w http.ResponseWriter, r *http.Request, project string) {
	h.mu.RLock()
	items := make([]subscription, 0, len(h.subs))

	for key, meta := range h.subs {
		if !inProject(key, project) {
			continue
		}

		items = append(items, h.subViewLocked(meta))
	}
	h.mu.RUnlock()

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	page, ok := pageOf(w, r, items)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSubscriptionsResponse{Subscriptions: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) listTopicSubscriptions(w http.ResponseWriter, r *http.Request, project, topicShort string) {
	if _, err := h.findQueueByName(r, topicShort); err != nil {
		writeErr(w, err)
		return
	}

	h.mu.RLock()
	names := make([]string, 0)

	topicKey := h.keyFor(project, topicShort)

	for subKey, meta := range h.subs {
		if meta.topic == topicKey && meta.end == nil && !meta.cfg.Detached {
			subProject, subName, _ := projectctx.Split(subKey)
			names = append(names, subscriptionName(subProject, subName))
		}
	}
	h.mu.RUnlock()

	sort.Strings(names)

	page, ok := pageOf(w, r, names)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listTopicSubscriptionsResponse{Subscriptions: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) pull(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	var req pullRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.MaxMessages <= 0 {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "max_messages must be a positive number")
		return
	}

	h.expireDeadLetters(r.Context(), h.now())

	h.mu.Lock()

	sub := h.subs[h.key(r, name)]
	if err := h.checkPull(name, sub); err != nil {
		h.mu.Unlock()
		writeErr(w, err)

		return
	}

	h.pruneLocked(sub.topic)
	msgs := h.deliver(sub, req.MaxMessages)
	h.mu.Unlock()

	h.flushDeadLetters(r.Context())

	writeJSON(w, http.StatusOK, pullResponse{ReceivedMessages: msgs})
}

func (h *Handler) modifyPushConfig(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	var req modifyPushConfigRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if err := h.setPushConfig(h.key(r, name), name, req.PushConfig); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

// setPushConfig replaces the push config unless the subscription already
// delivers to BigQuery, Cloud Storage or Bigtable.
func (h *Handler) setPushConfig(key, name string, push json.RawMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	sub, ok := h.subs[key]
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
	}

	next := sub.cfg
	next.PushConfig = push

	if err := h.checkDelivery(&next); err != nil {
		return err
	}

	sub.cfg = next

	return nil
}
