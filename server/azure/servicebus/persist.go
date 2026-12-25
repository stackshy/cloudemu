package servicebus

import (
	"encoding/json"
	"fmt"
)

// persistedNamespaces is the exported form of the control-plane state: every
// namespace with its queues, topics, subscriptions, rules, authorization rules
// and network rule set. Messages live in the messagequeue provider, which
// snapshots them itself under the same backing-store URLs.
type persistedNamespaces struct {
	Namespaces []*namespaceState `json:"namespaces"`
}

// ExportState captures every namespace for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedNamespaces{Namespaces: h.namespaces.SortedValues()})
	if err != nil {
		return nil, fmt.Errorf("servicebus: export namespaces: %w", err)
	}

	return raw, nil
}

// ImportState replaces every namespace with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedNamespaces
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("servicebus: import namespaces: %w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.namespaces.Clear()

	for _, ns := range in.Namespaces {
		fillNamespaceMaps(ns)
		h.namespaces.Set(nsKey(ns.Name), ns)
	}

	return nil
}

// fillNamespaceMaps allocates the child maps JSON leaves nil for an empty
// collection, so handlers can write into a restored namespace.
func fillNamespaceMaps(ns *namespaceState) {
	if ns.Queues == nil {
		ns.Queues = map[string]*queueRecord{}
	}

	if ns.Topics == nil {
		ns.Topics = map[string]*topicRecord{}
	}

	if ns.AuthRules == nil {
		ns.AuthRules = map[string]*authRuleRecord{}
	}

	for _, q := range ns.Queues {
		if q.AuthRules == nil {
			q.AuthRules = map[string]*authRuleRecord{}
		}
	}

	fillTopicMaps(ns.Topics)
}

// fillTopicMaps allocates each topic's nil subscription, rule and
// authorization-rule maps.
func fillTopicMaps(topics map[string]*topicRecord) {
	for _, t := range topics {
		if t.Subs == nil {
			t.Subs = map[string]*subscriptionRecord{}
		}

		if t.AuthRules == nil {
			t.AuthRules = map[string]*authRuleRecord{}
		}

		for _, s := range t.Subs {
			if s.Rules == nil {
				s.Rules = map[string]*ruleRecord{}
			}
		}
	}
}
