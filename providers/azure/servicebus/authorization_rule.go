package servicebus

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.AzureAuthorizationRules = (*Mock)(nil)

const (
	// defaultRootRuleName is the SAS rule every namespace gets by default.
	defaultRootRuleName = "RootManageSharedAccessKey"
	// maxAuthRulesPerScope is the number of SAS authorization rules Service Bus
	// allows on one namespace, queue or topic.
	maxAuthRulesPerScope = 12
	// sasKeyBytes is the length of a generated SAS key before base64 encoding.
	sasKeyBytes = 32

	rightListen = "Listen"
	rightSend   = "Send"
	rightManage = "Manage"

	primaryKeyType   = "PrimaryKey"
	secondaryKeyType = "SecondaryKey"
)

type authRuleRecord struct {
	Rights       []string
	PrimaryKey   string
	SecondaryKey string
}

func newAuthRule(rights ...string) *authRuleRecord {
	return &authRuleRecord{Rights: rights, PrimaryKey: generateKey(), SecondaryKey: generateKey()}
}

// generateKey returns a base64-encoded random SAS key.
func generateKey() string {
	b := make([]byte, sasKeyBytes)
	_, _ = rand.Read(b)

	return base64.StdEncoding.EncodeToString(b)
}

func (r *authRuleRecord) rule(ns *namespaceState, name string) *driver.AzureAuthorizationRule {
	return &driver.AzureAuthorizationRule{
		Name: name, Location: ns.Location, Rights: slices.Clone(r.Rights), PrimaryKey: r.PrimaryKey, SecondaryKey: r.SecondaryKey,
	}
}

// authRules returns the rule set scope names, or an error when the queue or
// topic is missing.
func (ns *namespaceState) authRules(scope *driver.AzureAuthorizationScope) (map[string]*authRuleRecord, error) {
	switch {
	case scope.Queue != "":
		if q, ok := ns.Queues[scope.Queue]; ok {
			return q.AuthRules, nil
		}
	case scope.Topic != "":
		if t, ok := ns.Topics[scope.Topic]; ok {
			return t.AuthRules, nil
		}
	default:
		return ns.AuthRules, nil
	}

	return nil, authScopeNotFound()
}

func authScopeNotFound() error {
	return cerrors.New(cerrors.NotFound, "authorization rule scope not found")
}

func authRuleNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "authorization rule not found: %s", name)
}

// getAuthRules returns the rules of scope and their namespace. Both are shared
// and read-only.
func (m *Mock) getAuthRules(scope *driver.AzureAuthorizationScope) (*namespaceState, map[string]*authRuleRecord, error) {
	ns, err := m.getNamespace(scope.Namespace)
	if err != nil {
		return nil, nil, authScopeNotFound()
	}

	rules, err := ns.authRules(scope)

	return ns, rules, err
}

// editAuthRules is editNamespace for the rules of scope. A missing namespace
// reads as a missing scope.
func (m *Mock) editAuthRules(
	scope *driver.AzureAuthorizationScope, fn func(ns *namespaceState, rules map[string]*authRuleRecord) error,
) error {
	found := false

	err := m.editNamespace(scope.Namespace, func(ns *namespaceState) error {
		found = true

		rules, err := ns.authRules(scope)
		if err != nil {
			return err
		}

		return fn(ns, rules)
	})
	if err != nil && !found {
		return authScopeNotFound()
	}

	return err
}

// PutAuthorizationRule creates a rule with generated keys, or replaces the
// rights of an existing one.
func (m *Mock) PutAuthorizationRule(
	_ context.Context, scope *driver.AzureAuthorizationScope, name string, rights []string,
) (*driver.AzureAuthorizationRule, error) {
	if err := checkRights(rights); err != nil {
		return nil, err
	}

	var out *driver.AzureAuthorizationRule

	err := m.editAuthRules(scope, func(ns *namespaceState, rules map[string]*authRuleRecord) error {
		rec, ok := rules[name]
		if !ok {
			if len(rules) >= maxAuthRulesPerScope {
				return badRequest("the maximum number of authorization rules has been reached")
			}

			rec = newAuthRule()
			rules[name] = rec
		}

		rec.Rights = slices.Clone(rights)
		out = rec.rule(ns, name)

		return nil
	})

	return out, err
}

// GetAuthorizationRule returns a rule with its keys.
func (m *Mock) GetAuthorizationRule(
	_ context.Context, scope *driver.AzureAuthorizationScope, name string,
) (*driver.AzureAuthorizationRule, error) {
	ns, rules, err := m.getAuthRules(scope)
	if err != nil {
		return nil, err
	}

	rec, ok := rules[name]
	if !ok {
		return nil, authRuleNotFound(name)
	}

	return rec.rule(ns, name), nil
}

// ListAuthorizationRules lists the rules of a namespace, queue or topic by
// name.
func (m *Mock) ListAuthorizationRules(
	_ context.Context, scope *driver.AzureAuthorizationScope,
) ([]driver.AzureAuthorizationRule, error) {
	ns, rules, err := m.getAuthRules(scope)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AzureAuthorizationRule, 0, len(rules))
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, *rules[name].rule(ns, name))
	}

	return out, nil
}

// DeleteAuthorizationRule deletes a rule.
func (m *Mock) DeleteAuthorizationRule(
	ctx context.Context, scope *driver.AzureAuthorizationScope, name string,
) (existed bool, err error) {
	defer m.Extensions().DeletedID(ctx, &err, ruleID(scope, name))

	err = m.editAuthRules(scope, func(_ *namespaceState, rules map[string]*authRuleRecord) error {
		_, existed = rules[name]
		delete(rules, name)

		return nil
	})

	return existed, err
}

// RegenerateAuthorizationKey replaces one of a rule's keys.
func (m *Mock) RegenerateAuthorizationKey(
	_ context.Context, scope *driver.AzureAuthorizationScope, name, keyType, key string,
) (*driver.AzureAuthorizationRule, error) {
	secondary := strings.EqualFold(keyType, secondaryKeyType)
	if !secondary && !strings.EqualFold(keyType, primaryKeyType) {
		return nil, badRequest("invalid keyType: %s", keyType)
	}

	if key == "" {
		key = generateKey()
	}

	var out *driver.AzureAuthorizationRule

	err := m.editAuthRules(scope, func(ns *namespaceState, rules map[string]*authRuleRecord) error {
		rec, ok := rules[name]
		if !ok {
			return authRuleNotFound(name)
		}

		if secondary {
			rec.SecondaryKey = key
		} else {
			rec.PrimaryKey = key
		}

		out = rec.rule(ns, name)

		return nil
	})

	return out, err
}

// checkRights mirrors Service Bus: rights is a non-empty subset of
// Listen/Send/Manage, and Manage requires both Listen and Send.
func checkRights(rights []string) error {
	if len(rights) == 0 {
		return badRequest("at least one access right is required")
	}

	have := map[string]bool{}

	for _, r := range rights {
		right, ok := canonical(r, "", rightListen, rightSend, rightManage)
		if !ok || right == "" {
			return badRequest("invalid access right: %s", r)
		}

		have[right] = true
	}

	if have[rightManage] && (!have[rightListen] || !have[rightSend]) {
		return badRequest("Manage right requires Listen and Send rights")
	}

	return nil
}
