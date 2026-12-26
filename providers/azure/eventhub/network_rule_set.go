package eventhub

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

// PutNetworkRuleSet replaces the network rule set of a namespace.
func (m *Mock) PutNetworkRuleSet(
	_ context.Context, ref driver.NamespaceRef, in *driver.NetworkRuleSet,
) (*driver.NetworkRuleSet, error) {
	stored := in.Clone()
	out := in.Clone()

	err := m.mutateNamespace(ref, func(ns *namespaceData) error {
		ns.NetworkRuleSet = &stored
		out.Location = ns.Namespace.Location

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// GetNetworkRuleSet returns the network rule set of a namespace, which allows
// everything until it is first written.
func (m *Mock) GetNetworkRuleSet(_ context.Context, ref driver.NamespaceRef) (*driver.NetworkRuleSet, error) {
	ns, err := m.namespace(ref)
	if err != nil {
		return nil, err
	}

	out := driver.NetworkRuleSet{
		DefaultAction:       "Allow",
		PublicNetworkAccess: "Enabled",
		VirtualNetworkRules: []json.RawMessage{},
		IPRules:             []driver.IPRule{},
	}
	if ns.NetworkRuleSet != nil {
		out = ns.NetworkRuleSet.Clone()
	}

	out.Location = ns.Namespace.Location

	return &out, nil
}
