package fcm

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

var _ driver.GCPMessages = (*Mock)(nil)

const (
	// directTopic stores the messages that name no topic: those addressed to a
	// fid, a token or a condition.
	directTopic = "_fcm_token_target"

	// maxTopicNameLen is the longest topic name FCM accepts.
	maxTopicNameLen = 900

	conditionField = "message.condition"

	// maxConditionTopics is the number of topics a condition may name.
	maxConditionTopics = 5

	// blanks may stand between the parts of a condition.
	blanks = " \t\r\n"

	targetFID       = "fid"
	targetToken     = "token"
	targetTopic     = "topic"
	targetCondition = "condition"
)

// CheckMessageTarget implements driver.GCPMessages.
func (*Mock) CheckMessageTarget(_ context.Context, token, topic, condition string) error {
	return checkMessage(&driver.GCPMessage{Token: token, Topic: topic, Condition: condition})
}

// SendMessage implements driver.GCPMessages.
//
//cloudemu:name Publish
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) SendMessage(ctx context.Context, input driver.GCPMessage) (*driver.PublishOutput, error) {
	if err := checkMessage(&input); err != nil {
		return nil, err
	}

	if input.ValidateOnly {
		return &driver.PublishOutput{MessageID: driver.GCPDryRunMessageID}, nil
	}

	topic, err := m.ensureTopic(ctx, &input)
	if err != nil {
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

// checkMessage refuses a message FCM refuses.
func checkMessage(msg *driver.GCPMessage) error {
	if msg.MessageMissing {
		return errors.New(errors.InvalidArgument, "message is required")
	}

	if err := checkTarget(msg); err != nil {
		return err
	}

	if err := checkDataKeys("message.data", msg.Data); err != nil {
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
func checkTarget(msg *driver.GCPMessage) error {
	var set []string

	for _, target := range []struct{ field, value string }{
		{targetFID, msg.FID},
		{targetToken, msg.Token},
		{targetTopic, msg.Topic},
		{targetCondition, msg.Condition},
	} {
		if target.value != "" {
			set = append(set, target.field)
		}
	}

	switch len(set) {
	case 0:
		return errors.NewReason(errors.InvalidArgument, "INVALID_ARGUMENT",
			"exactly one of fid, token, topic, condition is required")
	case 1:
		return nil
	default:
		return errors.NewReasonf(errors.InvalidArgument, "INVALID_ARGUMENT",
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
func (m *Mock) ensureTopic(ctx context.Context, msg *driver.GCPMessage) (string, error) {
	name := msg.Topic
	if name == "" {
		name = directTopic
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

// conditionParser reads a topic condition such as
// 'a' in topics && ('b' in topics || 'c' in topics). It keeps a count of open
// parentheses instead of recursing, so nesting in a request costs no stack.
type conditionParser struct {
	rest    string
	open    int  // parentheses not closed yet
	operand bool // a topic test, a "!" or a "(" comes next
	names   map[string]struct{}
}

// checkCondition refuses a condition that is not a boolean expression of
// 'name' in topics tests, or that names more than five topics.
func checkCondition(cond string) error {
	p := conditionParser{rest: strings.TrimLeft(cond, blanks), operand: true, names: map[string]struct{}{}}

	for p.rest != "" {
		step := p.operator
		if p.operand {
			step = p.topicTest
		}

		if err := step(); err != nil {
			return err
		}

		p.rest = strings.TrimLeft(p.rest, blanks)
	}

	if p.operand {
		return conditionError("it ends where 'name' in topics is expected")
	}

	if p.open > 0 {
		return conditionError("a parenthesis is not closed")
	}

	return nil
}

// topicTest reads one "(", one "!" or one 'name' in topics.
func (p *conditionParser) topicTest() error {
	switch p.rest[0] {
	case '(':
		p.open++
		p.rest = p.rest[1:]

		return nil
	case '!':
		p.rest = p.rest[1:]

		return nil
	}

	name, rest, ok := cutTopicTest(p.rest)
	if !ok {
		return errors.Newf(errors.InvalidArgument,
			"%s: invalid condition, expected 'name' in topics at %q", conditionField, p.rest)
	}

	if err := checkTopicName(conditionField, name); err != nil {
		return err
	}

	p.names[name] = struct{}{}
	if len(p.names) > maxConditionTopics {
		return errors.Newf(errors.InvalidArgument,
			"%s: a condition may name at most %d topics", conditionField, maxConditionTopics)
	}

	p.rest, p.operand = rest, false

	return nil
}

// operator reads what may follow a topic test: ")", "&&" or "||".
func (p *conditionParser) operator() error {
	if p.open > 0 && p.rest[0] == ')' {
		p.open--
		p.rest = p.rest[1:]

		return nil
	}

	for _, op := range []string{"&&", "||"} {
		if rest, ok := strings.CutPrefix(p.rest, op); ok {
			p.rest, p.operand = rest, true

			return nil
		}
	}

	return errors.Newf(errors.InvalidArgument,
		"%s: invalid condition, expected && or || at %q", conditionField, p.rest)
}

// cutTopicTest splits a leading 'name' in topics off s. The keywords match in
// any case.
func cutTopicTest(s string) (name, rest string, ok bool) {
	s, ok = strings.CutPrefix(s, "'")
	if !ok {
		return "", "", false
	}

	name, rest, ok = strings.Cut(s, "'")
	if !ok {
		return "", "", false
	}

	for _, word := range []string{"in", "topics"} {
		rest = strings.TrimLeft(rest, blanks)

		end := strings.IndexFunc(rest, notLetter)
		if end < 0 {
			end = len(rest)
		}

		if !strings.EqualFold(rest[:end], word) {
			return "", "", false
		}

		rest = rest[end:]
	}

	return name, rest, true
}

// notLetter reports whether r ends a keyword.
func notLetter(r rune) bool {
	return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

// conditionError refuses an incomplete condition.
func conditionError(reason string) error {
	return errors.Newf(errors.InvalidArgument, "%s: invalid condition, %s", conditionField, reason)
}
