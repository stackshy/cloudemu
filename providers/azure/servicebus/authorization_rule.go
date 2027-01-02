package servicebus

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"maps"
	"slices"
	"strings"
	"time"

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
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func newAuthRule(now time.Time, rights ...string) *authRuleRecord {
	return &authRuleRecord{
		Rights:       rights,
		PrimaryKey:   generateKey(),
		SecondaryKey: generateKey(),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// generateKey returns a base64-encoded random SAS key.
func generateKey() string {
	b := make([]byte, sasKeyBytes)
	_, _ = rand.Read(b)

	return base64.StdEncoding.EncodeToString(b)
}

// scopedRule is rule with the queue or topic of scope as it was created.
func (r *authRuleRecord) scopedRule(ns *namespaceState, scope *driver.AzureAuthorizationScope, name string) *driver.AzureAuthorizationRule {
	out := r.rule(ns, name)
	out.Queue, out.Topic = ns.scopeNames(scope)

	return out
}

func (r *authRuleRecord) rule(ns *namespaceState, name string) *driver.AzureAuthorizationRule {
	return &driver.AzureAuthorizationRule{
		Name:         name,
		Location:     ns.Location,
		Rights:       slices.Clone(r.Rights),
		PrimaryKey:   r.PrimaryKey,
		SecondaryKey: r.SecondaryKey,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
	}
}

func sortedAuthRules(ns *namespaceState, rules map[string]*authRuleRecord) []driver.AzureAuthorizationRule {
	if len(rules) == 0 {
		return nil
	}

	out := make([]driver.AzureAuthorizationRule, 0, len(rules))
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, *rules[name].rule(ns, name))
	}

	return out
}

// authRules returns the rule set scope names, or an error when the queue or
// topic is missing.
func (ns *namespaceState) authRules(scope *driver.AzureAuthorizationScope) (map[string]*authRuleRecord, error) {
	switch {
	case scope.Queue != "":
		if q, ok := ns.Queues[entityKey(ns.Queues, scope.Queue)]; ok {
			return q.AuthRules, nil
		}
	case scope.Topic != "":
		if t, ok := ns.Topics[entityKey(ns.Topics, scope.Topic)]; ok {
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
	normRights, err := normalizeRights(rights)
	if err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()

	var out *driver.AzureAuthorizationRule

	err = m.editAuthRules(scope, func(ns *namespaceState, rules map[string]*authRuleRecord) error {
		rec, ok := rules[name]
		if !ok {
			if len(rules) >= maxAuthRulesPerScope {
				return badRequest("the maximum number of authorization rules has been reached")
			}

			rec = newAuthRule(now)
			rules[name] = rec
		}

		if rec.CreatedAt.IsZero() {
			rec.CreatedAt = now
		}

		rec.Rights = normRights
		rec.UpdatedAt = now
		out = rec.scopedRule(ns, scope, name)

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

	return rec.scopedRule(ns, scope, name), nil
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
		out = append(out, *rules[name].scopedRule(ns, scope, name))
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

	now := m.opts.Clock.Now().UTC()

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

		rec.UpdatedAt = now
		out = rec.scopedRule(ns, scope, name)

		return nil
	})

	return out, err
}

// normalizeRights mirrors Service Bus: rights is a non-empty subset of
// Listen/Send/Manage, and Manage requires both Listen and Send.
func normalizeRights(rights []string) ([]string, error) {
	if len(rights) == 0 {
		return nil, badRequest("at least one access right is required")
	}

	have := map[string]bool{}
	out := make([]string, 0, len(rights))

	for _, r := range rights {
		right, ok := canonical(r, "", rightListen, rightSend, rightManage)
		if !ok || right == "" {
			return nil, badRequest("invalid access right: %s", r)
		}

		have[right] = true

		out = append(out, right)
	}

	if have[rightManage] && (!have[rightListen] || !have[rightSend]) {
		return nil, badRequest("Manage right requires Listen and Send rights")
	}

	return out, nil
}

func buildEntityAuthRules(
	existing map[string]*authRuleRecord, incoming []driver.AzureAuthorizationRule, now time.Time,
) (map[string]*authRuleRecord, error) {
	if incoming == nil {
		return nil, nil
	}

	if len(incoming) > maxAuthRulesPerScope {
		return nil, badRequest("the maximum number of authorization rules has been reached")
	}

	out := make(map[string]*authRuleRecord, len(incoming))
	seen := make(map[string]struct{}, len(incoming))

	for i := range incoming {
		in := &incoming[i]
		if in.Name == "" {
			return nil, badRequest("authorization rule name is required")
		}

		fold := strings.ToLower(in.Name)
		if _, dup := seen[fold]; dup {
			return nil, badRequest("duplicate authorization rule name: %s", in.Name)
		}

		seen[fold] = struct{}{}

		rights, err := normalizeRights(in.Rights)
		if err != nil {
			return nil, err
		}

		out[in.Name] = buildAuthRuleRecord(existing[in.Name], in, rights, now)
	}

	return out, nil
}

func buildAuthRuleRecord(
	prev *authRuleRecord, in *driver.AzureAuthorizationRule, rights []string, now time.Time,
) *authRuleRecord {
	rec := &authRuleRecord{
		Rights:       rights,
		PrimaryKey:   in.PrimaryKey,
		SecondaryKey: in.SecondaryKey,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if prev != nil {
		if !prev.CreatedAt.IsZero() {
			rec.CreatedAt = prev.CreatedAt
		}

		if rec.PrimaryKey == "" {
			rec.PrimaryKey = prev.PrimaryKey
		}

		if rec.SecondaryKey == "" {
			rec.SecondaryKey = prev.SecondaryKey
		}
	}

	if rec.PrimaryKey == "" {
		rec.PrimaryKey = generateKey()
	}

	if rec.SecondaryKey == "" {
		rec.SecondaryKey = generateKey()
	}

	return rec
}
