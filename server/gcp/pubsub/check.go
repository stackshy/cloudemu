package pubsub

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pubsublimits"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// checkSubscription validates a subscription's configurable fields.
func (h *Handler) checkSubscription(project string, s *subscription) error {
	if len(s.Filter) > maxFilterBytes {
		return invalidArg("filter must be at most %d bytes", maxFilterBytes)
	}

	for _, err := range []error{
		pubsublimits.CheckLabels(s.Labels),
		pubsublimits.CheckRetention(s.MessageRetentionDuration),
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

	if p == nil || p.DeadLetterTopic == "" {
		return nil
	}

	if n := p.MaxDeliveryAttempts; n != 0 && (n < minDeliveryAttempts || n > maxDeliveryAttempts) {
		return invalidArg("maxDeliveryAttempts must be between 5 and 100, got %d", n)
	}

	topicProject := scope.FromPath(p.DeadLetterTopic)
	if topicProject == "" {
		topicProject = project
	}

	name := shortName(p.DeadLetterTopic)
	if err := h.topicExists(context.Background(), topicProject, name); err != nil {
		return cerrors.Newf(cerrors.NotFound, "dead letter topic %s not found", name)
	}

	return nil
}
