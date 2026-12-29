package fcm

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

var _ driver.GCPMessages = (*Mock)(nil)

// directTopic holds the messages sent to a token or a condition.
const directTopic = "_fcm_token_target"

// CheckMessageTarget implements driver.GCPMessages.
func (*Mock) CheckMessageTarget(_ context.Context, token, topic, condition string) error {
	targets := 0

	for _, t := range []string{token, topic, condition} {
		if t != "" {
			targets++
		}
	}

	switch {
	case targets == 0:
		return errors.NewReason(errors.InvalidArgument, "INVALID_ARGUMENT", "exactly one of token, topic, condition is required")
	case targets > 1:
		return errors.NewReason(errors.InvalidArgument, "INVALID_ARGUMENT", "exactly one of token, topic, condition may be set")
	}

	return nil
}

// SendMessage implements driver.GCPMessages.
//
//cloudemu:name Publish
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) SendMessage(ctx context.Context, input driver.GCPMessage) (*driver.PublishOutput, error) {
	if err := m.CheckMessageTarget(ctx, input.Token, input.Topic, input.Condition); err != nil {
		return nil, err
	}

	topic := input.Topic
	if topic == "" {
		topic = directTopic
	}

	if _, err := m.CreateTopic(ctx, driver.TopicConfig{Name: topic}); err != nil && !errors.IsAlreadyExists(err) {
		return nil, err
	}

	return m.Publish(ctx, driver.PublishInput{
		TopicID: topic, Subject: input.Title, Message: messageText(&input), Attributes: input.Data,
	})
}

// messageText is the stored text of a message. One without a notification has
// none, and Publish takes no empty text.
func messageText(msg *driver.GCPMessage) string {
	switch {
	case msg.Body != "":
		return msg.Body
	case len(msg.Data) > 0:
		return "data"
	}

	return "message"
}
