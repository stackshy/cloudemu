package route53resolver

import (
	"context"
	"sort"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// fwRuleKey builds the composite store key identifying a rule within a group.
func fwRuleKey(groupID, domainListID, qtype string) string {
	return groupID + "|" + domainListID + "|" + qtype
}

func cloneFWRule(r *driver.FirewallRule) driver.FirewallRule { return *r }

// ruleFromInput materializes a stored rule from an input, stamping timestamps.
func (m *Mock) ruleFromInput(in *driver.FirewallRuleInput) *driver.FirewallRule {
	blockResponse := in.BlockResponse
	if in.Action == actionBlock && blockResponse == "" {
		blockResponse = blockRespNoData
	}

	return &driver.FirewallRule{
		FirewallRuleGroupID:             in.FirewallRuleGroupID,
		FirewallDomainListID:            in.FirewallDomainListID,
		Name:                            in.Name,
		Priority:                        in.Priority,
		Action:                          in.Action,
		BlockResponse:                   blockResponse,
		BlockOverrideDomain:             in.BlockOverrideDomain,
		BlockOverrideDNSType:            in.BlockOverrideDNSType,
		BlockOverrideTTL:                in.BlockOverrideTTL,
		Qtype:                           in.Qtype,
		ConfidenceThreshold:             in.ConfidenceThreshold,
		DNSThreatProtection:             in.DNSThreatProtection,
		FirewallDomainRedirectionAction: in.FirewallDomainRedirectionAction,
		CreatorRequestID:                in.CreatorRequestID,
		Status:                          fwStatusComplete,
		CreatedAt:                       m.now(),
		ModifiedAt:                      m.now(),
	}
}

// refreshRuleCount recomputes a rule group's RuleCount. Caller holds m.mu.
func (m *Mock) refreshRuleCount(groupID string) {
	g, ok := m.fwRuleGroups.Get(groupID)
	if !ok {
		return
	}

	var n int

	for _, r := range m.fwRules.All() {
		if r.FirewallRuleGroupID == groupID {
			n++
		}
	}

	g.RuleCount = i32(n)
}

func (m *Mock) createRuleLocked(in *driver.FirewallRuleInput) (*driver.FirewallRule, error) {
	if !m.fwRuleGroups.Has(in.FirewallRuleGroupID) {
		return nil, fwRuleGroupNotFound(in.FirewallRuleGroupID)
	}

	key := fwRuleKey(in.FirewallRuleGroupID, in.FirewallDomainListID, in.Qtype)
	if m.fwRules.Has(key) {
		return nil, errors.Newf(errors.AlreadyExists,
			"firewall rule already exists in group %q for domain-list %q qtype %q",
			in.FirewallRuleGroupID, in.FirewallDomainListID, in.Qtype)
	}

	if err := m.validateFirewallRule(in, ""); err != nil {
		return nil, err
	}

	r := m.ruleFromInput(in)
	m.fwRules.Set(key, r)
	m.refreshRuleCount(in.FirewallRuleGroupID)

	return r, nil
}

func (m *Mock) updateRuleLocked(in *driver.FirewallRuleInput) (*driver.FirewallRule, error) {
	key := fwRuleKey(in.FirewallRuleGroupID, in.FirewallDomainListID, in.Qtype)

	r, ok := m.fwRules.Get(key)
	if !ok {
		return nil, errors.Newf(errors.NotFound,
			"firewall rule for group %q domain-list %q not found", in.FirewallRuleGroupID, in.FirewallDomainListID)
	}

	updated := m.ruleFromInput(in)
	updated.CreatedAt = r.CreatedAt
	m.fwRules.Set(key, updated)

	return updated, nil
}

func (m *Mock) deleteRuleLocked(groupID, domainListID, qtype string) (*driver.FirewallRule, error) {
	key := fwRuleKey(groupID, domainListID, qtype)

	r, ok := m.fwRules.Get(key)
	if !ok {
		return nil, errors.Newf(errors.NotFound,
			"firewall rule for group %q domain-list %q not found", groupID, domainListID)
	}

	m.fwRules.Delete(key)
	m.refreshRuleCount(groupID)

	out := cloneFWRule(r)
	out.Status = fwStatusDeleting

	return &out, nil
}

func (m *Mock) CreateFirewallRule(_ context.Context, in *driver.FirewallRuleInput) (*driver.FirewallRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.createRuleLocked(in)
	if err != nil {
		return nil, err
	}

	out := cloneFWRule(r)

	return &out, nil
}

func (m *Mock) UpdateFirewallRule(_ context.Context, in *driver.FirewallRuleInput) (*driver.FirewallRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// A missing rule is reported as NotFound before any priority check.
	if key := fwRuleKey(in.FirewallRuleGroupID, in.FirewallDomainListID, in.Qtype); m.fwRules.Has(key) {
		if err := m.validateFirewallRule(in, key); err != nil {
			return nil, err
		}
	}

	r, err := m.updateRuleLocked(in)
	if err != nil {
		return nil, err
	}

	out := cloneFWRule(r)

	return &out, nil
}

func (m *Mock) DeleteFirewallRule(
	_ context.Context, groupID, domainListID, qtype string,
) (*driver.FirewallRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteRuleLocked(groupID, domainListID, qtype)
}

func (m *Mock) ListFirewallRules(
	_ context.Context, groupID string, o driver.ListOptions,
) ([]driver.FirewallRule, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]driver.FirewallRule, 0)

	for _, r := range m.fwRules.All() {
		if r.FirewallRuleGroupID == groupID {
			out = append(out, cloneFWRule(r))
		}
	}

	// Deterministic order: by priority, then a stable tiebreaker on
	// (domain-list, qtype) so equal-priority rules never reorder across calls.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}

		if out[i].FirewallDomainListID != out[j].FirewallDomainListID {
			return out[i].FirewallDomainListID < out[j].FirewallDomainListID
		}

		return out[i].Qtype < out[j].Qtype
	})

	return paginate(out, o, boundsDefault)
}

// BatchCreateFirewallRules is atomic: it validates every entry (group exists,
// no existing or in-batch duplicate key) before applying any, so the returned
// slice can never exceed what was stored.
func (m *Mock) BatchCreateFirewallRules(
	_ context.Context, in []driver.FirewallRuleInput,
) ([]driver.FirewallRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	seen := make(map[string]struct{}, len(in))
	seenPrio := make(map[string]struct{}, len(in))

	for i := range in {
		if !m.fwRuleGroups.Has(in[i].FirewallRuleGroupID) {
			return nil, fwRuleGroupNotFound(in[i].FirewallRuleGroupID)
		}

		key := fwRuleKey(in[i].FirewallRuleGroupID, in[i].FirewallDomainListID, in[i].Qtype)
		if _, dup := seen[key]; dup || m.fwRules.Has(key) {
			return nil, errors.Newf(errors.AlreadyExists,
				"duplicate firewall rule in group %q for domain-list %q qtype %q",
				in[i].FirewallRuleGroupID, in[i].FirewallDomainListID, in[i].Qtype)
		}

		prio := in[i].FirewallRuleGroupID + "|" + strconv.Itoa(int(in[i].Priority))
		if _, dup := seenPrio[prio]; dup {
			return nil, validationErr("duplicate Priority %d in batch for firewall rule group %q",
				in[i].Priority, in[i].FirewallRuleGroupID)
		}

		seenPrio[prio] = struct{}{}

		if err := m.validateFirewallRule(&in[i], ""); err != nil {
			return nil, err
		}

		seen[key] = struct{}{}
	}

	return m.applyRuleBatch(in), nil
}

// applyRuleBatch stores each validated rule and refreshes its group's count.
// Caller holds m.mu and has already validated the batch.
func (m *Mock) applyRuleBatch(in []driver.FirewallRuleInput) []driver.FirewallRule {
	out := make([]driver.FirewallRule, 0, len(in))

	for i := range in {
		r := m.ruleFromInput(&in[i])
		out = append(out, cloneFWRule(r))

		m.fwRules.Set(fwRuleKey(in[i].FirewallRuleGroupID, in[i].FirewallDomainListID, in[i].Qtype), r)
		m.refreshRuleCount(in[i].FirewallRuleGroupID)
	}

	return out
}

// BatchUpdateFirewallRules is atomic: every target rule must exist before any
// update is applied.
func (m *Mock) BatchUpdateFirewallRules(
	_ context.Context, in []driver.FirewallRuleInput,
) ([]driver.FirewallRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i := range in {
		key := fwRuleKey(in[i].FirewallRuleGroupID, in[i].FirewallDomainListID, in[i].Qtype)
		if !m.fwRules.Has(key) {
			return nil, errors.Newf(errors.NotFound,
				"firewall rule for group %q domain-list %q not found",
				in[i].FirewallRuleGroupID, in[i].FirewallDomainListID)
		}
	}

	if err := m.validateBatchPriorities(in); err != nil {
		return nil, err
	}

	out := make([]driver.FirewallRule, 0, len(in))

	for i := range in {
		r, _ := m.updateRuleLocked(&in[i])
		out = append(out, cloneFWRule(r))
	}

	return out, nil
}

// BatchDeleteFirewallRules is atomic: every target rule must exist before any
// deletion is applied.
func (m *Mock) BatchDeleteFirewallRules(
	_ context.Context, groupID string, keys []driver.FirewallRuleKey,
) ([]driver.FirewallRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, k := range keys {
		if !m.fwRules.Has(fwRuleKey(groupID, k.FirewallDomainListID, k.Qtype)) {
			return nil, errors.Newf(errors.NotFound,
				"firewall rule for group %q domain-list %q not found", groupID, k.FirewallDomainListID)
		}
	}

	out := make([]driver.FirewallRule, 0, len(keys))

	for _, k := range keys {
		r, _ := m.deleteRuleLocked(groupID, k.FirewallDomainListID, k.Qtype)
		out = append(out, *r)
	}

	return out, nil
}

// validateBatchPriorities checks that applying every update leaves each rule
// group with unique, positive priorities. Priorities are checked against the
// final state so a batch may swap two rules' priorities.
func (m *Mock) validateBatchPriorities(in []driver.FirewallRuleInput) error {
	type slot struct {
		group string
		prio  int32
	}

	final := make(map[string]slot)
	for key, r := range m.fwRules.All() {
		final[key] = slot{r.FirewallRuleGroupID, r.Priority}
	}

	for i := range in {
		if in[i].Priority < minFirewallRulePriority {
			return validationErr("Priority must be a positive integer, got %d", in[i].Priority)
		}

		final[fwRuleKey(in[i].FirewallRuleGroupID, in[i].FirewallDomainListID, in[i].Qtype)] =
			slot{in[i].FirewallRuleGroupID, in[i].Priority}
	}

	seen := make(map[slot]struct{}, len(final))

	for _, sl := range final {
		if _, dup := seen[sl]; dup {
			return validationErr("Priority %d is used by more than one rule in firewall rule group %q", sl.prio, sl.group)
		}

		seen[sl] = struct{}{}
	}

	return nil
}
