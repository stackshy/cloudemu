package pubsub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
)

const (
	deletedSchemaName = "_deleted-schema_"
	encodingBinary    = "BINARY"
	encodingJSON      = "JSON"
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

// checkTopic validates the writable topic fields.
func (h *Handler) checkTopic(project string, t *topic) error {
	if err := checkLabels(t.Labels); err != nil {
		return err
	}

	if err := checkRetention(t.MessageRetentionDuration); err != nil {
		return err
	}

	return h.checkSchemaSettings(project, t.SchemaSettings)
}

// checkTopicPatch validates only the fields the update mask names.
func (h *Handler) checkTopicPatch(project string, src *topic, masks []string) error {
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

	return h.checkTopic(project, &changed)
}

func (h *Handler) checkSchemaSettings(project string, raw json.RawMessage) error {
	s, ok := parseSchemaSettings(raw)
	if !ok {
		return nil
	}

	switch s.Encoding {
	case "", "ENCODING_UNSPECIFIED", encodingJSON, encodingBinary:
	default:
		return invalidArg("schemaSettings.encoding must be JSON or BINARY")
	}

	h.mu.RLock()
	defer h.mu.RUnlock()

	st, exists := h.schemas[h.refKeyIn(project, s.Schema)]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "Schema not found: %s", s.Schema)
	}

	first, last, ok := revisionRange(st, &s)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Schema revision not found for %s", s.Schema)
	}

	if first > last {
		return invalidArg("schemaSettings.firstRevisionId must not be newer than lastRevisionId")
	}

	return nil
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

		s.Schema = deletedSchemaName
		if raw, err := json.Marshal(s); err == nil {
			ts.schemaSettings = raw
		}
	}
}

// checkSchema rejects messages that do not conform to the topic's Avro schema.
// Protocol buffer schemas are not checked. Decoding runs outside h.mu.
func (h *Handler) checkSchema(project, topicKey string, msgs []pubsubMessage) error {
	s, accepted, err := h.topicSchema(project, topicKey)
	if err != nil || len(accepted) == 0 {
		return err
	}

	for i := range msgs {
		data, err := base64.StdEncoding.DecodeString(msgs[i].Data)
		if err != nil || !conforms(accepted, data, s.Encoding == encodingBinary) {
			return invalidArg("Request contains an invalid argument: the message does not conform to the schema %s", s.Schema)
		}
	}

	return nil
}

// topicSchema resolves the topic's schema settings to the Avro types a message
// may match.
func (h *Handler) topicSchema(project, topicKey string) (s schemaSettingsJSON, accepted []*avroType, err error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	ts, ok := h.topics[topicKey]
	if !ok {
		return s, nil, nil
	}

	s, ok = parseSchemaSettings(ts.schemaSettings)
	if !ok {
		return s, nil, nil
	}

	if s.Schema == deletedSchemaName {
		return s, nil, cerrors.New(cerrors.FailedPrecondition, "the topic's schema has been deleted")
	}

	st, ok := h.schemas[h.refKeyIn(project, s.Schema)]
	if !ok {
		return s, nil, nil
	}

	first, last, ok := revisionRange(st, &s)
	if !ok {
		return s, nil, cerrors.New(cerrors.FailedPrecondition, "a schema revision the topic is pinned to has been deleted")
	}

	return s, acceptedRevisions(st.revisions[first : last+1]), nil
}

// revisionRange returns the indices of the topic's first and last allowed
// revisions, with ok false when a named revision does not exist.
func revisionRange(st *schemaState, s *schemaSettingsJSON) (first, last int, ok bool) {
	first, last = 0, len(st.revisions)-1
	foundFirst, foundLast := s.FirstRevisionID == "", s.LastRevisionID == ""

	for i := range st.revisions {
		if st.revisions[i].id == s.FirstRevisionID {
			first, foundFirst = i, true
		}

		if st.revisions[i].id == s.LastRevisionID {
			last, foundLast = i, true
		}
	}

	return first, last, foundFirst && foundLast
}

// acceptedRevisions parses the Avro revisions.
func acceptedRevisions(revs []schemaRevision) []*avroType {
	var out []*avroType

	for i := range revs {
		if !strings.EqualFold(revs[i].typ, schemaTypeAvro) {
			continue
		}

		if t, err := parseAvro(revs[i].definition); err == nil {
			out = append(out, t)
		}
	}

	return out
}

func conforms(accepted []*avroType, data []byte, binaryEncoded bool) bool {
	for _, t := range accepted {
		if binaryEncoded && t.matchBinary(data) || !binaryEncoded && t.matchJSON(data) {
			return true
		}
	}

	return false
}

// checkSubscription validates a subscription's configurable fields.
func (h *Handler) checkSubscription(project string, s *subscription) error {
	if len(s.Filter) > maxFilterBytes {
		return invalidArg("filter must be at most %d bytes", maxFilterBytes)
	}

	for _, err := range []error{
		checkLabels(s.Labels),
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
