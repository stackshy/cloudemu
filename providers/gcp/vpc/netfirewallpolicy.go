package vpc

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	fieldRules          = "rules"
	fieldMirroringRules = "packetMirroringRules"
	fieldAssociations   = "associations"
	fieldPriority       = "priority"
	fieldAction         = "action"
	fieldDirection      = "direction"
	fieldMatch          = "match"
	fieldShortName      = "shortName"
	fieldParent         = "parent"
	fieldTarget         = "attachmentTarget"

	policyKind      = "compute#firewallPolicy"
	ruleKind        = "compute#firewallPolicyRule"
	fieldSrcRanges  = "srcIpRanges"
	fieldDestRanges = "destIpRanges"
	anyIPv6         = "::/0"

	fieldLayer4 = "layer4Configs"

	actionGotoNext = "goto_next"
	directionIn    = "INGRESS"
	directionOut   = "EGRESS"

	// maxPolicyRules bounds the rules a request can accumulate on one policy.
	maxPolicyRules        = 1000
	maxPolicyAssociations = 100
	maxRulePriority       = math.MaxInt32

	// The four lowest priorities hold the predefined goto_next rules.
	firstDefaultPriority = math.MaxInt32 - 3
)

func firewallPolicySpec() netSpec {
	return netSpec{
		kind: policyKind, global: true, regional: true, fingerprint: true,
		patchable: []string{fieldDescription},
		prepare:   prepareFirewallPolicy,
	}
}

func prepareFirewallPolicy(m *Mock, key driver.GCPNetKey, obj map[string]any) error {
	if err := checkEnum(obj, "policyType", "VPC_POLICY", "RDMA_ROCE_POLICY", "ULL_POLICY"); err != nil {
		return err
	}

	if key.Scope == driver.GCPScopeOrganization {
		if err := m.prepareOrgPolicy(obj); err != nil {
			return err
		}
	} else {
		delete(obj, fieldParent)
		delete(obj, fieldShortName)
	}

	delete(obj, fieldAssociations)
	delete(obj, fieldMirroringRules)

	obj[fieldRules] = defaultRules()
	obj[fieldFingerprint] = contentFingerprint(obj)

	return nil
}

// prepareOrgPolicy checks a hierarchical policy: a parent organization or
// folder, and a short name unique under it.
func (m *Mock) prepareOrgPolicy(obj map[string]any) error {
	parent := str(obj, fieldParent)
	if !validParent(parent) {
		return invalidField("parentId", parent, "Must be organizations/{id} or folders/{id}.")
	}

	short := str(obj, fieldShortName)
	if short == "" {
		short = str(obj, "displayName")
	}

	if short == "" {
		return requiredField("resource.shortName")
	}

	obj[fieldShortName] = short

	return m.checkShortName(parent, short, "")
}

func validParent(parent string) bool {
	id, ok := strings.CutPrefix(parent, "organizations/")
	if !ok {
		id, ok = strings.CutPrefix(parent, "folders/")
	}

	return ok && id != "" && !strings.Contains(id, "/")
}

func (m *Mock) checkShortName(parent, short, self string) error {
	for _, r := range m.netResources.All() {
		if r.Scope != driver.GCPScopeOrganization || r.Name == self {
			continue
		}

		obj, err := decodeObject(r.Body)
		if err == nil && str(obj, fieldParent) == parent && str(obj, fieldShortName) == short {
			return cerrors.Newf(cerrors.AlreadyExists,
				"A firewall policy with short name '%s' already exists under '%s'", short, parent)
		}
	}

	return nil
}

// defaultRules are the predefined rules every firewall policy starts with:
// each direction and address family hands evaluation to the next step.
func defaultRules() []any {
	specs := []struct {
		priority  int
		direction string
		field     string
		ranges    string
	}{
		{firstDefaultPriority, directionIn, fieldSrcRanges, anyIPv6},
		{firstDefaultPriority + 1, directionOut, fieldDestRanges, anyIPv6},
		{firstDefaultPriority + 2, directionIn, fieldSrcRanges, allTrafficCIDR},
		{firstDefaultPriority + 3, directionOut, fieldDestRanges, allTrafficCIDR},
	}

	out := make([]any, 0, len(specs))

	for _, s := range specs {
		out = append(out, map[string]any{
			fieldKind: ruleKind, fieldPriority: float64(s.priority), fieldDirection: s.direction,
			fieldAction: actionGotoNext, "enableLogging": false,
			fieldMatch: map[string]any{
				s.field:     []any{s.ranges},
				fieldLayer4: []any{map[string]any{"ipProtocol": "all"}},
			},
		})
	}

	return out
}

func ruleField(mirroring bool) string {
	if mirroring {
		return fieldMirroringRules
	}

	return fieldRules
}

func rulePriority(rule any) (int64, bool) {
	r, _ := rule.(map[string]any)
	p, ok := num(r, fieldPriority)

	return int64(p), ok
}

func findRule(rules []any, priority int64) int {
	return findRuleExcept(rules, priority, -1)
}

// findRuleExcept returns the index of a rule at priority other than skip, or -1.
func findRuleExcept(rules []any, priority int64, skip int) int {
	for i, r := range rules {
		if p, ok := rulePriority(r); ok && p == priority && i != skip {
			return i
		}
	}

	return -1
}

func noRule(priority int64) error {
	return invalidField(fieldPriority, strconv.FormatInt(priority, 10),
		"The firewall policy does not contain a rule at priority "+strconv.FormatInt(priority, 10)+".")
}

func sortRules(rules []any) {
	sort.SliceStable(rules, func(i, j int) bool {
		a, _ := rulePriority(rules[i])
		b, _ := rulePriority(rules[j])

		return a < b
	})
}

// checkRule validates a firewall policy rule and fills its defaults.
func (m *Mock) checkRule(rule map[string]any, project string, mirroring bool) error {
	p, ok := num(rule, fieldPriority)
	if !ok {
		return requiredField("resource.priority")
	}

	if p < 0 || p > maxRulePriority || p != math.Trunc(p) {
		return invalidField("resource.priority", strconv.FormatFloat(p, 'f', -1, 64),
			"Must be between 0 and 2147483647.")
	}

	if err := checkRuleAction(rule, mirroring); err != nil {
		return err
	}

	setDefault(rule, fieldDirection, directionIn)

	if err := checkEnum(rule, fieldDirection, directionIn, directionOut); err != nil {
		return err
	}

	if err := checkRuleMatch(object(rule, fieldMatch)); err != nil {
		return err
	}

	rule[fieldKind] = ruleKind
	setDefault(rule, "enableLogging", false)

	return m.canonicalTargets(rule, project)
}

// checkRuleMatch requires a rule's match to name its protocols, and its IP
// ranges and ports to be well formed.
func checkRuleMatch(match map[string]any) error {
	configs := list(match, fieldLayer4)
	if len(configs) == 0 {
		return requiredField("resource.match.layer4Configs")
	}

	for _, field := range []string{fieldSrcRanges, fieldDestRanges} {
		for i, raw := range list(match, field) {
			if err := checkFirewallRange(fmt.Sprintf("resource.match.%s[%d]", field, i), fmt.Sprint(raw)); err != nil {
				return err
			}
		}
	}

	for i, raw := range configs {
		config, _ := raw.(map[string]any)

		for j, port := range list(config, "ports") {
			if s := fmt.Sprint(port); !validPortRange(s) {
				return invalidField(fmt.Sprintf("resource.match.layer4Configs[%d].ports[%d]", i, j), s,
					"Must be a port number between 0 and 65535 or a range of them.")
			}
		}
	}

	return nil
}

// validPortRange reports whether s is a port ("22") or an ascending port range
// ("80-90").
func validPortRange(s string) bool {
	const portBits = 16

	first, last, isRange := strings.Cut(s, "-")
	if !isRange {
		last = first
	}

	from, err := strconv.ParseUint(first, 10, portBits)
	if err != nil {
		return false
	}

	to, err := strconv.ParseUint(last, 10, portBits)

	return err == nil && from <= to
}

func checkRuleAction(rule map[string]any, mirroring bool) error {
	if str(rule, fieldAction) == "" {
		return requiredField("resource.action")
	}

	if mirroring {
		return checkEnum(rule, fieldAction, "mirror", "do_not_mirror", actionGotoNext)
	}

	return checkEnum(rule, fieldAction, "allow", "deny", actionGotoNext,
		"apply_security_profile_group", "fire_and_forget")
}

// canonicalTargets checks the rule's target networks exist and stores them as
// relative paths.
func (m *Mock) canonicalTargets(rule map[string]any, project string) error {
	targets := list(rule, "targetResources")

	for i, t := range targets {
		s, _ := t.(string)

		path, err := m.networkRef(s, project)
		if err != nil {
			return err
		}

		targets[i] = path
	}

	return nil
}

// AddGCPPolicyRule adds a rule at a free priority.
//
//nolint:gocritic // the ref is a value key, as in the driver interface
//cloudemu:operation compute
func (m *Mock) AddGCPPolicyRule(_ context.Context, ref driver.GCPPolicyRuleRef, body json.RawMessage) error {
	rule, err := decodeObject(body)
	if err != nil {
		return err
	}

	return m.mutatePolicy(ref.Policy, func(obj map[string]any) error {
		if err := m.checkRule(rule, ref.Policy.Project, ref.Mirroring); err != nil {
			return err
		}

		field := ruleField(ref.Mirroring)
		rules := list(obj, field)
		p, _ := rulePriority(rule)

		if findRule(rules, p) >= 0 {
			return cerrors.New(cerrors.InvalidArgument, "Cannot have rules with the same priorities.")
		}

		if len(rules) >= maxPolicyRules {
			return cerrors.New(cerrors.ResourceExhausted, "the firewall policy has too many rules")
		}

		next := append(append([]any(nil), rules...), rule)
		sortRules(next)
		obj[field] = next

		return nil
	})
}

func (m *Mock) mutatePolicy(key driver.GCPNetKey, fn func(map[string]any) error) error {
	if key.Collection != ColFirewallPolicies {
		return netNotFound(key)
	}

	_, err := m.mutate(key, fn)

	return err
}

func (m *Mock) policyObject(key driver.GCPNetKey) (map[string]any, error) {
	rec, ok := m.netResources.Get(netStoreKey(key))
	if !ok || key.Collection != ColFirewallPolicies {
		return nil, netNotFound(key)
	}

	return decodeObject(rec.Body)
}

// GetGCPPolicyRule returns the rule at ref's priority.
//
//nolint:gocritic // the ref is a value key, as in the driver interface
func (m *Mock) GetGCPPolicyRule(_ context.Context, ref driver.GCPPolicyRuleRef) (json.RawMessage, error) {
	obj, err := m.policyObject(ref.Policy)
	if err != nil {
		return nil, err
	}

	rules := list(obj, ruleField(ref.Mirroring))

	i := findRule(rules, ref.Priority)
	if i < 0 {
		return nil, noRule(ref.Priority)
	}

	return json.Marshal(rules[i])
}

// PatchGCPPolicyRule merges patch into the rule at ref's priority.
//
//nolint:gocritic // the ref is a value key, as in the driver interface
//cloudemu:operation compute
func (m *Mock) PatchGCPPolicyRule(_ context.Context, ref driver.GCPPolicyRuleRef, body json.RawMessage) error {
	patch, err := decodeObject(body)
	if err != nil {
		return err
	}

	return m.mutatePolicy(ref.Policy, func(obj map[string]any) error {
		field := ruleField(ref.Mirroring)
		rules := append([]any(nil), list(obj, field)...)

		i := findRule(rules, ref.Priority)
		if i < 0 {
			return noRule(ref.Priority)
		}

		if ref.Priority >= firstDefaultPriority {
			return cerrors.New(cerrors.InvalidArgument, "Predefined rules cannot be changed.")
		}

		rule, _ := rules[i].(map[string]any)
		for k, v := range patch {
			rule[k] = v
		}

		if err := m.checkRule(rule, ref.Policy.Project, ref.Mirroring); err != nil {
			return err
		}

		p, _ := rulePriority(rule)
		if findRuleExcept(rules, p, i) >= 0 {
			return cerrors.New(cerrors.InvalidArgument, "Cannot have rules with the same priorities.")
		}

		sortRules(rules)
		obj[field] = rules

		return nil
	})
}

// RemoveGCPPolicyRule removes a rule other than the predefined ones.
//
//nolint:gocritic // the ref is a value key, as in the driver interface
//cloudemu:operation compute
func (m *Mock) RemoveGCPPolicyRule(_ context.Context, ref driver.GCPPolicyRuleRef) error {
	return m.mutatePolicy(ref.Policy, func(obj map[string]any) error {
		field := ruleField(ref.Mirroring)
		rules := list(obj, field)

		i := findRule(rules, ref.Priority)
		if i < 0 {
			return noRule(ref.Priority)
		}

		if ref.Priority >= firstDefaultPriority {
			return cerrors.New(cerrors.InvalidArgument, "Predefined rules cannot be removed.")
		}

		obj[field] = append(append([]any(nil), rules[:i]...), rules[i+1:]...)

		return nil
	})
}

// CloneGCPPolicyRules replaces dst's rules with those of src.
//
//cloudemu:operation compute
func (m *Mock) CloneGCPPolicyRules(_ context.Context, dst, src driver.GCPNetKey) error {
	from, err := m.policyObject(src)
	if err != nil {
		return err
	}

	return m.mutatePolicy(dst, func(obj map[string]any) error {
		obj[fieldRules] = from[fieldRules]
		return nil
	})
}

func findAssociation(assocs []any, name string) int {
	for i, a := range assocs {
		o, _ := a.(map[string]any)
		if str(o, fieldName) == name {
			return i
		}
	}

	return -1
}

// AddGCPPolicyAssociation attaches a policy to a network, or to an
// organization or folder for a hierarchical policy. A target takes one policy
// per scope; replace detaches the one it has.
//
//cloudemu:operation compute
func (m *Mock) AddGCPPolicyAssociation(_ context.Context, key driver.GCPNetKey, body json.RawMessage,
	replace bool,
) error {
	assoc, err := decodeObject(body)
	if err != nil {
		return err
	}

	if str(assoc, fieldName) == "" {
		return requiredField("resource.name")
	}

	return m.mutatePolicy(key, func(obj map[string]any) error {
		if err := m.checkTarget(key, assoc); err != nil {
			return err
		}

		assocs := list(obj, fieldAssociations)
		if findAssociation(assocs, str(assoc, fieldName)) >= 0 {
			return cerrors.Newf(cerrors.AlreadyExists, "An association named '%s' already exists", str(assoc, fieldName))
		}

		if len(assocs) >= maxPolicyAssociations {
			return cerrors.New(cerrors.ResourceExhausted, "the firewall policy has too many associations")
		}

		if err := m.releaseTarget(key, str(assoc, fieldTarget), replace); err != nil {
			return err
		}

		assoc["firewallPolicyId"] = str(obj, fieldID)
		if short := str(obj, fieldShortName); short != "" {
			assoc[fieldShortName] = short
		}

		obj[fieldAssociations] = append(append([]any(nil), assocs...), assoc)

		return nil
	})
}

func (m *Mock) checkTarget(key driver.GCPNetKey, assoc map[string]any) error {
	target := str(assoc, fieldTarget)

	if key.Scope == driver.GCPScopeOrganization {
		if !validParent(target) {
			return invalidField("resource.attachmentTarget", target, "Must be organizations/{id} or folders/{id}.")
		}

		return nil
	}

	path, err := m.networkRef(target, key.Project)
	if err != nil {
		return err
	}

	assoc[fieldTarget] = path

	return nil
}

// releaseTarget makes sure no other policy of the same scope holds target.
// The caller holds netMu.
func (m *Mock) releaseTarget(key driver.GCPNetKey, target string, replace bool) error {
	for storeKey, r := range m.netResources.All() {
		if r.Collection != ColFirewallPolicies || r.Scope != key.Scope || storeKey == netStoreKey(key) {
			continue
		}

		obj, err := decodeObject(r.Body)
		if err != nil {
			continue
		}

		assocs := list(obj, fieldAssociations)

		i := indexOfTarget(assocs, target)
		if i < 0 {
			continue
		}

		if !replace {
			return cerrors.Newf(cerrors.InvalidArgument,
				"'%s' already has an association with firewall policy '%s'", target, r.Name)
		}

		obj[fieldAssociations] = append(append([]any(nil), assocs[:i]...), assocs[i+1:]...)

		next, err := encodeRecord(r.GCPNetKey, r.ID, obj)
		if err != nil {
			return err
		}

		m.netResources.Set(storeKey, next)
	}

	return nil
}

func indexOfTarget(assocs []any, target string) int {
	for i, a := range assocs {
		o, _ := a.(map[string]any)
		if str(o, fieldTarget) == target {
			return i
		}
	}

	return -1
}

func noAssociation(name string) error {
	return cerrors.Newf(cerrors.NotFound, "The association '%s' was not found", name)
}

// GetGCPPolicyAssociation returns one association of a policy.
func (m *Mock) GetGCPPolicyAssociation(_ context.Context, key driver.GCPNetKey, name string,
) (json.RawMessage, error) {
	obj, err := m.policyObject(key)
	if err != nil {
		return nil, err
	}

	assocs := list(obj, fieldAssociations)

	i := findAssociation(assocs, name)
	if i < 0 {
		return nil, noAssociation(name)
	}

	return json.Marshal(assocs[i])
}

// RemoveGCPPolicyAssociation detaches one association.
//
//cloudemu:operation compute
func (m *Mock) RemoveGCPPolicyAssociation(_ context.Context, key driver.GCPNetKey, name string) error {
	return m.mutatePolicy(key, func(obj map[string]any) error {
		assocs := list(obj, fieldAssociations)

		i := findAssociation(assocs, name)
		if i < 0 {
			return noAssociation(name)
		}

		obj[fieldAssociations] = append(append([]any(nil), assocs[:i]...), assocs[i+1:]...)

		return nil
	})
}

// ListGCPPolicyAssociations returns the hierarchical associations on target.
func (m *Mock) ListGCPPolicyAssociations(ctx context.Context, target string) ([]json.RawMessage, error) {
	policies, err := m.ListGCPNetResources(ctx, ColFirewallPolicies, "", driver.GCPScopeOrganization)
	if err != nil {
		return nil, err
	}

	var out []json.RawMessage

	for i := range policies {
		obj, err := decodeObject(policies[i].Body)
		if err != nil {
			return nil, err
		}

		for _, a := range list(obj, fieldAssociations) {
			o, _ := a.(map[string]any)
			if target != "" && str(o, fieldTarget) != target {
				continue
			}

			b, err := json.Marshal(o)
			if err != nil {
				return nil, err
			}

			out = append(out, b)
		}
	}

	return out, nil
}

// MoveGCPFirewallPolicy moves a hierarchical policy under another parent.
//
//cloudemu:operation compute
func (m *Mock) MoveGCPFirewallPolicy(_ context.Context, key driver.GCPNetKey, parent string) error {
	if key.Scope != driver.GCPScopeOrganization {
		return netNotFound(key)
	}

	if !validParent(parent) {
		return invalidField("parentId", parent, "Must be organizations/{id} or folders/{id}.")
	}

	return m.mutatePolicy(key, func(obj map[string]any) error {
		if err := m.checkShortName(parent, str(obj, fieldShortName), key.Name); err != nil {
			return err
		}

		obj[fieldParent] = parent

		return nil
	})
}

// GCPEffectivePolicies returns the network firewall policies associated with a
// network: the global one, then the regional one of region when set.
func (m *Mock) GCPEffectivePolicies(ctx context.Context, networkPath, region string) ([]json.RawMessage, error) {
	key, ok := parseRef(networkPath)
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid network %q", networkPath)
	}

	policies, err := m.ListGCPNetResources(ctx, ColFirewallPolicies, key.Project, "")
	if err != nil {
		return nil, err
	}

	var out []json.RawMessage

	for i := range policies {
		scope := policies[i].Scope
		if scope != driver.GCPScopeGlobal && scope != region {
			continue
		}

		eff, ok, err := effectivePolicy(&policies[i], networkPath)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, eff)
		}
	}

	return out, nil
}

func effectivePolicy(r *driver.GCPNetResource, networkPath string) (json.RawMessage, bool, error) {
	obj, err := decodeObject(r.Body)
	if err != nil {
		return nil, false, err
	}

	if indexOfTarget(list(obj, fieldAssociations), networkPath) < 0 {
		return nil, false, nil
	}

	kind := "NETWORK"
	if r.Scope != driver.GCPScopeGlobal {
		kind = "NETWORK_REGIONAL"
	}

	b, err := json.Marshal(map[string]any{
		fieldName: r.Name, "type": kind, fieldRules: obj[fieldRules],
	})

	return b, err == nil, err
}
