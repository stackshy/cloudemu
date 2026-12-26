package pubsub

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.PubSubDeliveries = (*Mock)(nil)

// PushTargets lists the push and trigger subscriptions a message is sent to:
// the ones that existed when it was published and are not detached.
//
//cloudemu:nointercept the push delivery loop reads its targets through it; no Pub/Sub operation
func (m *Mock) PushTargets(project, topic string, index int) []driver.PubSubPushTarget {
	key := m.logKey(project, topic)

	return m.pushTargets(func(s *subscriptionState) bool {
		return s.LogKey == key && !s.Settings.Detached && s.End == nil && index >= s.Start
	})
}

func (m *Mock) pushTargets(match func(*subscriptionState) bool) []driver.PubSubPushTarget {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	var out []driver.PubSubPushTarget

	for _, s := range m.subs.byKey {
		if !match(s) {
			continue
		}

		t := driver.PubSubPushTarget{Project: s.Project, Name: s.Name, Endpoint: pushEndpoint(s.Settings.PushConfig), Trigger: s.Trigger}

		if t.Endpoint != "" || t.Trigger != "" {
			out = append(out, t)
		}
	}

	return out
}

// pushEndpoint is the endpoint a push config names, "" for a pull subscription.
func pushEndpoint(raw json.RawMessage) string {
	var c struct {
		PushEndpoint string `json:"pushEndpoint"`
	}

	if len(raw) == 0 || json.Unmarshal(raw, &c) != nil {
		return ""
	}

	return c.PushEndpoint
}

// AckPushed acknowledges a message a push endpoint accepted, unless it was
// trimmed while it was delivered.
//
//cloudemu:nointercept the push delivery loop reports to it; no Pub/Sub operation
func (m *Mock) AckPushed(project, subscription string, index int) {
	_ = m.subs.with(m.logKey(project, subscription), func(s *subscriptionState) error {
		if index >= m.topicLog(s.LogKey).Base {
			s.ack(index)
		}

		return nil
	})
}
