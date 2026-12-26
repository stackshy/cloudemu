package pubsub

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// schemaSettingsJSON is the parsed topic.schemaSettings.
type schemaSettingsJSON struct {
	Schema          string `json:"schema"`
	Encoding        string `json:"encoding"`
	FirstRevisionID string `json:"firstRevisionId"`
	LastRevisionID  string `json:"lastRevisionId"`
}

func parseSchemaSettings(raw json.RawMessage) (s schemaSettingsJSON, ok bool) {
	ok = len(raw) > 0 && json.Unmarshal(raw, &s) == nil && s.Schema != ""

	return s, ok
}

func (s *schemaSettingsJSON) driver() mqdriver.GCPSchemaSettings {
	return mqdriver.GCPSchemaSettings{
		Schema: s.Schema, Encoding: s.Encoding, FirstRevisionID: s.FirstRevisionID, LastRevisionID: s.LastRevisionID,
	}
}

// checkTopic validates the writable topic fields.
func (h *Handler) checkTopic(ctx context.Context, t *topic) error {
	x, err := h.gcpExtras()
	if err != nil {
		return err
	}

	if err := x.CheckLabels(t.Labels); err != nil {
		return err
	}

	if err := checkRetention(t.MessageRetentionDuration); err != nil {
		return err
	}

	s, ok := parseSchemaSettings(t.SchemaSettings)
	if !ok {
		return nil
	}

	return x.CheckSchemaSettings(ctx, s.driver())
}

// checkTopicPatch validates only the fields the update mask names.
func (h *Handler) checkTopicPatch(ctx context.Context, src *topic, masks []string) error {
	var changed topic

	for _, m := range masks {
		switch m {
		case maskLabels:
			changed.Labels = src.Labels
		case maskMessageRetention:
			changed.MessageRetentionDuration = src.MessageRetentionDuration
		case maskSchemaSettings:
			changed.SchemaSettings = src.SchemaSettings
		}
	}

	return h.checkTopic(ctx, &changed)
}

// markSchemaDeletedLocked repoints topics that used a deleted schema at
// "_deleted-schema_". The caller holds h.mu.
func (h *Handler) markSchemaDeletedLocked(project, name string) {
	key := h.keyFor(project, name)

	for topicKey, ts := range h.topics {
		s, ok := parseSchemaSettings(ts.schemaSettings)
		topicProject, _, _ := projectctx.Split(topicKey)

		if !ok || h.refKeyIn(topicProject, s.Schema) != key {
			continue
		}

		s.Schema = mqdriver.GCPDeletedSchema
		if raw, err := json.Marshal(s); err == nil {
			ts.schemaSettings = raw
		}
	}
}

// checkSchema asks the backend whether messages conform to the topic's schema.
// Decoding runs outside h.mu.
func (h *Handler) checkSchema(ctx context.Context, topicKey string, msgs []pubsubMessage) error {
	x, err := h.gcpExtras()
	if err != nil {
		return err
	}

	s, revisions, err := h.topicSchema(ctx, x, topicKey)
	if err != nil || len(revisions) == 0 {
		return err
	}

	data := make([][]byte, 0, len(msgs))
	for i := range msgs {
		data = append(data, []byte(decodeData(msgs[i].Data)))
	}

	return x.CheckTopicMessages(s, revisions, data)
}

// topicSchema resolves the topic's schema settings to the revisions a message
// may match. h.mu is held across both steps, so a schema is not deleted between
// them.
func (h *Handler) topicSchema(
	ctx context.Context, x mqdriver.GCPSchemas, topicKey string,
) (s mqdriver.GCPSchemaSettings, revisions []mqdriver.GCPSchema, err error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	ts, ok := h.topics[topicKey]
	if !ok {
		return s, nil, nil
	}

	parsed, ok := parseSchemaSettings(ts.schemaSettings)
	if !ok {
		return s, nil, nil
	}

	s = parsed.driver()
	revisions, err = x.TopicSchemas(ctx, s)

	return s, revisions, err
}

// checkSubscription validates a subscription's configurable fields.
func (h *Handler) checkSubscription(project string, s *subscription) error {
	x, err := h.gcpExtras()
	if err != nil {
		return err
	}

	if len(s.Filter) > maxFilterBytes {
		return invalidArg("filter must be at most %d bytes", maxFilterBytes)
	}

	for _, err := range []error{
		x.CheckLabels(s.Labels),
		checkRetention(s.MessageRetentionDuration),
		checkExpiration(s.ExpirationPolicy, s.MessageRetentionDuration),
		checkRetryPolicy(s.RetryPolicy),
	} {
		if err != nil {
			return err
		}
	}

	return h.checkDeadLetter(project, s.DeadLetterPolicy)
}

func (h *Handler) checkDeadLetter(project string, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}

	var p *deadLetterPolicyJSON
	if err := json.Unmarshal(raw, &p); err != nil {
		return invalidArg("invalid deadLetterPolicy")
	}

	if p == nil {
		return nil
	}

	if n := p.MaxDeliveryAttempts; n != 0 && (n < minDeliveryAttempts || n > maxDeliveryAttempts) {
		return invalidArg("maxDeliveryAttempts must be between 5 and 100, got %d", n)
	}

	if p.DeadLetterTopic == "" {
		return nil
	}

	topicProject := projectctx.FromPath(p.DeadLetterTopic)
	if topicProject == "" {
		topicProject = project
	}

	return h.topicMustExist(topicProject, shortName(p.DeadLetterTopic))
}

func (h *Handler) topicMustExist(project, name string) error {
	queues, err := h.mq.ListQueues(projectctx.WithProject(context.Background(), project), "")
	if err != nil {
		return err
	}

	for i := range queues {
		if queues[i].Name == name {
			return nil
		}
	}

	return cerrors.Newf(cerrors.NotFound, "dead letter topic %s not found", name)
}
