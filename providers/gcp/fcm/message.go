package fcm

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const (
	// deviceTopic stores the messages that name no topic: those addressed to a
	// fid, a token or a condition.
	deviceTopic = "_fcm_token_target"

	// dryRunMessageID is the message id FCM answers a validate_only send with.
	dryRunMessageID = "fake_message_id"
)

// checkTarget enforces that a message names exactly one target.
func checkTarget(msg *driver.FCMMessage) error {
	var set []string

	for _, target := range []struct{ field, value string }{
		{"fid", msg.FID},
		{"token", msg.Token},
		{"topic", msg.Topic},
		{"condition", msg.Condition},
	} {
		if target.value != "" {
			set = append(set, target.field)
		}
	}

	switch len(set) {
	case 0:
		return errors.New(errors.InvalidArgument, "exactly one of fid, token, topic, condition is required")
	case 1:
		return nil
	default:
		return errors.Newf(errors.InvalidArgument,
			"exactly one of fid, token, topic, condition may be set, got %s", strings.Join(set, ", "))
	}
}

// ensureTopic returns the topic that stores msg, created if it does not exist.
func (m *Mock) ensureTopic(ctx context.Context, msg *driver.FCMMessage) (string, error) {
	name := msg.Topic
	if name == "" {
		name = deviceTopic
	}

	if m.topics.Has(name) {
		return name, nil
	}

	_, err := m.CreateTopic(ctx, driver.TopicConfig{Name: name})
	if err != nil && !errors.IsAlreadyExists(err) {
		return "", err
	}

	return name, nil
}
