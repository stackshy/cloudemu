package eventhub

import (
	"encoding/json"
	"fmt"
)

// persistedNamespaces is the exported form of the handler's state: every
// namespace with its event hubs, consumer groups, authorization rules, keys
// and network rule set.
type persistedNamespaces struct {
	Namespaces []*namespaceState `json:"namespaces"`
}

// ExportState captures every namespace for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedNamespaces{Namespaces: h.namespaces.SortedValues()})
	if err != nil {
		return nil, fmt.Errorf("eventhub: export namespaces: %w", err)
	}

	return raw, nil
}

// ImportState replaces every namespace with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedNamespaces
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("eventhub: import namespaces: %w", err)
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
	if ns.EventHubs == nil {
		ns.EventHubs = map[string]*eventHubRecord{}
	}

	if ns.AuthRules == nil {
		ns.AuthRules = map[string]*authRuleRecord{}
	}

	for _, eh := range ns.EventHubs {
		if eh.ConsumerGroups == nil {
			eh.ConsumerGroups = map[string]*consumerGroupRecord{}
		}

		if eh.AuthRules == nil {
			eh.AuthRules = map[string]*authRuleRecord{}
		}
	}
}
