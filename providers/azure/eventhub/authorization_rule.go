package eventhub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

const (
	// rootRuleName is the rule every namespace is created with.
	rootRuleName = "RootManageSharedAccessKey"
	sasKeyBytes  = 32
)

// ruleData is a stored authorization rule with its keys.
type ruleData struct {
	Rule         driver.AuthorizationRule `json:"rule"`
	PrimaryKey   string                   `json:"primaryKey"`
	SecondaryKey string                   `json:"secondaryKey"`
}

func newRule(name string, rights []string) ruleData {
	return ruleData{
		Rule:         driver.AuthorizationRule{Name: name, Rights: slices.Clone(rights)},
		PrimaryKey:   newKey(),
		SecondaryKey: newKey(),
	}
}

// newKey returns a random base64 SAS key.
func newKey() string {
	b := make([]byte, sasKeyBytes)
	_, _ = rand.Read(b)

	return base64.StdEncoding.EncodeToString(b)
}

// CreateOrUpdateAuthorizationRule creates a rule with new keys, or replaces
// the rights of an existing one and keeps its keys.
func (m *Mock) CreateOrUpdateAuthorizationRule(
	_ context.Context, owner driver.RuleOwner, name string, rights []string,
) (*driver.AuthorizationRule, error) {
	var out driver.AuthorizationRule

	err := m.mutateRules(owner, func(rules map[string]ruleData) error {
		rule, ok := rules[name]
		if ok {
			rule.Rule.Rights = slices.Clone(rights)
		} else {
			rule = newRule(name, rights)
		}

		rules[name] = rule
		out = rule.Rule.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// GetAuthorizationRule returns one rule.
func (m *Mock) GetAuthorizationRule(
	_ context.Context, owner driver.RuleOwner, name string,
) (*driver.AuthorizationRule, error) {
	rule, err := m.rule(owner, name)
	if err != nil {
		return nil, err
	}

	out := rule.Rule.Clone()

	return &out, nil
}

// DeleteAuthorizationRule deletes a rule.
func (m *Mock) DeleteAuthorizationRule(ctx context.Context, owner driver.RuleOwner, name string) (_ bool, err error) {
	defer m.Extensions().DeletedID(ctx, &err, ruleID(owner, name))

	existed := false

	err = m.mutateRules(owner, func(rules map[string]ruleData) error {
		_, existed = rules[name]
		delete(rules, name)

		return nil
	})

	return existed, err
}

// ListAuthorizationRules returns the rules of a namespace or event hub,
// ordered by name.
func (m *Mock) ListAuthorizationRules(_ context.Context, owner driver.RuleOwner) ([]driver.AuthorizationRule, error) {
	rules, err := m.rules(owner)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AuthorizationRule, 0, len(rules))
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, rules[name].Rule.Clone())
	}

	return out, nil
}

// ListKeys returns the keys and connection strings of a rule.
func (m *Mock) ListKeys(_ context.Context, owner driver.RuleOwner, name string) (*driver.AccessKeys, error) {
	rule, err := m.rule(owner, name)
	if err != nil {
		return nil, err
	}

	return accessKeys(owner, rule), nil
}

// RegenerateKeys replaces one key of a rule.
func (m *Mock) RegenerateKeys(
	_ context.Context, owner driver.RuleOwner, name, keyType, key string,
) (*driver.AccessKeys, error) {
	if key == "" {
		key = newKey()
	}

	var out *driver.AccessKeys

	err := m.mutateRules(owner, func(rules map[string]ruleData) error {
		rule, ok := rules[name]
		if !ok {
			return ruleNotFound(name)
		}

		if equal(keyType, driver.KeyTypeSecondary) {
			rule.SecondaryKey = key
		} else {
			rule.PrimaryKey = key
		}

		rules[name] = rule
		out = accessKeys(owner, rule)

		return nil
	})

	return out, err
}

// rules returns the stored rules of owner. The map is shared and read-only.
func (m *Mock) rules(owner driver.RuleOwner) (map[string]ruleData, error) {
	ns, err := m.namespace(owner.Namespace)
	if err != nil {
		return nil, ownerNotFound()
	}

	return ns.rulesOf(owner.Hub)
}

// rulesOf returns the rules of the event hub hub, or of the namespace when
// hub is empty.
func (d *namespaceData) rulesOf(hub string) (map[string]ruleData, error) {
	if hub == "" {
		return d.Rules, nil
	}

	h, ok := d.Hubs[storedName(d.Hubs, hub)]
	if !ok {
		return nil, ownerNotFound()
	}

	return h.Rules, nil
}

func (m *Mock) rule(owner driver.RuleOwner, name string) (ruleData, error) {
	rules, err := m.rules(owner)
	if err != nil {
		return ruleData{}, err
	}

	rule, ok := rules[name]
	if !ok {
		return ruleData{}, ruleNotFound(name)
	}

	return rule, nil
}

// mutateRules edits the rules of owner atomically; the edit is dropped when fn
// fails.
func (m *Mock) mutateRules(owner driver.RuleOwner, fn func(map[string]ruleData) error) error {
	found := false

	err := m.mutateNamespace(owner.Namespace, func(ns *namespaceData) error {
		found = true

		rules, err := ns.rulesOf(owner.Hub)
		if err != nil {
			return err
		}

		return fn(rules)
	})

	if !found {
		return ownerNotFound()
	}

	return err
}

func ownerNotFound() error {
	return cerrors.New(cerrors.NotFound, "authorization rule scope not found")
}

func ruleNotFound(name string) error {
	return cerrors.New(cerrors.NotFound, "authorization rule not found: "+name)
}

func accessKeys(owner driver.RuleOwner, rule ruleData) *driver.AccessKeys {
	return &driver.AccessKeys{
		KeyName:                   rule.Rule.Name,
		PrimaryKey:                rule.PrimaryKey,
		SecondaryKey:              rule.SecondaryKey,
		PrimaryConnectionString:   connectionString(owner, rule.Rule.Name, rule.PrimaryKey),
		SecondaryConnectionString: connectionString(owner, rule.Rule.Name, rule.SecondaryKey),
	}
}

func connectionString(owner driver.RuleOwner, rule, key string) string {
	cs := "Endpoint=sb://" + owner.Namespace.Name + hostSuffix + "/;SharedAccessKeyName=" + rule + ";SharedAccessKey=" + key
	if owner.Hub != "" {
		cs += ";EntityPath=" + owner.Hub
	}

	return cs
}
