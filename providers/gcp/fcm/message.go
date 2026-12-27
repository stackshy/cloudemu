package fcm

import (
	"context"
	"maps"
	"slices"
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

	// maxTopicNameLen is the longest topic name FCM accepts.
	maxTopicNameLen = 900
)

// checkMessage refuses a message FCM refuses.
func checkMessage(msg *driver.FCMMessage) error {
	if err := checkTarget(msg); err != nil {
		return err
	}

	if err := checkDataKeys("message.android.data", msg.AndroidData); err != nil {
		return err
	}

	switch {
	case msg.Topic != "":
		return checkTopicName("message.topic", msg.Topic)
	case msg.Condition != "":
		return checkCondition(msg.Condition)
	default:
		return nil
	}
}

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

// checkDataKeys refuses a payload with a key FCM uses itself. field names the
// payload in the error; of several such keys it names the first in order.
func checkDataKeys(field string, data map[string]string) error {
	for _, key := range slices.Sorted(maps.Keys(data)) {
		if reservedDataKey(key) {
			return errors.Newf(errors.InvalidArgument, "%s: invalid data key %q, it is reserved by FCM", field, key)
		}
	}

	return nil
}

// reservedDataKey reports whether FCM uses key itself. Other words FCM knows,
// such as collapse_key, are allowed in a payload.
func reservedDataKey(key string) bool {
	switch key {
	case "from", "gcm", "message_type":
		return true
	default:
		return strings.HasPrefix(key, "google.") || strings.HasPrefix(key, "gcm.notification.")
	}
}

// checkTopicName enforces the topic name pattern of FCM,
// [a-zA-Z0-9-_.~%]{1,900}. field names the value in the error.
func checkTopicName(field, name string) error {
	if len(name) > maxTopicNameLen {
		return errors.Newf(errors.InvalidArgument,
			"%s: topic name has %d characters, at most %d are allowed", field, len(name), maxTopicNameLen)
	}

	if name == "" || strings.ContainsFunc(name, notTopicChar) {
		return errors.Newf(errors.InvalidArgument,
			"%s: invalid topic name %q, it must match [a-zA-Z0-9-_.~%%]{1,%d}", field, name, maxTopicNameLen)
	}

	return nil
}

// notTopicChar reports whether r cannot appear in a topic name.
func notTopicChar(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return false
	default:
		return !strings.ContainsRune("-_.~%", r)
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
