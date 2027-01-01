package aoss

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/aoss/driver"
)

const (
	maxLifecycleDocBytes = 20480
	maxDescriptionLen    = 1000
	minRetentionHours    = 24
	maxRetentionDays     = 3650
	hoursPerDay          = 24
	resourceTypeIndex    = "index"
	indexResourcePrefix  = "index/"
)

//nolint:gochecknoglobals // static validation set and pattern
var (
	validLifecycleTypes = map[string]bool{driver.LifecyclePolicyRetention: true}
	retentionPattern    = regexp.MustCompile(`^(\d+)([hd])$`)
)

type lifecycleDoc struct {
	Rules               []lifecycleRule `json:"Rules"`
	MinIndexRetention   *string         `json:"MinIndexRetention"`
	NoMinIndexRetention *bool           `json:"NoMinIndexRetention"`
}

type lifecycleRule struct {
	ResourceType        string   `json:"ResourceType"`
	Resource            []string `json:"Resource"`
	MinIndexRetention   *string  `json:"MinIndexRetention"`
	NoMinIndexRetention *bool    `json:"NoMinIndexRetention"`
}

// retention is the resolved retention of one rule: either a duration string or
// indefinite.
type retention struct {
	period     string
	indefinite bool
}

// parseRetention validates a MinIndexRetention/NoMinIndexRetention pair and
// returns the resolved value, or ok=false when neither is set.
func parseRetention(minRet *string, noMin *bool) (r retention, ok bool, err error) {
	if minRet != nil && noMin != nil {
		return r, false, validation("MinIndexRetention and NoMinIndexRetention cannot both be set")
	}

	if noMin != nil {
		if !*noMin {
			return r, false, validation("NoMinIndexRetention must be true when set")
		}

		return retention{indefinite: true}, true, nil
	}

	if minRet == nil {
		return r, false, nil
	}

	if cerr := checkRetentionPeriod(*minRet); cerr != nil {
		return r, false, cerr
	}

	return retention{period: *minRet}, true, nil
}

// checkRetentionPeriod validates a MinIndexRetention value: hours or days, from
// 24h to 3650d.
func checkRetentionPeriod(v string) error {
	m := retentionPattern.FindStringSubmatch(v)
	if m == nil {
		return validation("MinIndexRetention %q must be a number of hours or days such as 24h or 15d", v)
	}

	n, err := strconv.Atoi(m[1])
	if err != nil {
		return validation("MinIndexRetention %q is out of range", v)
	}

	hours := n
	if m[2] == "d" {
		hours = n * hoursPerDay
	}

	if hours < minRetentionHours || hours > maxRetentionDays*hoursPerDay {
		return validation("MinIndexRetention must be between %dh and %dd", minRetentionHours, maxRetentionDays)
	}

	return nil
}

// parseLifecycleDocument validates a lifecycle policy document and returns each
// rule's resolved retention.
func parseLifecycleDocument(raw []byte) (rules []lifecycleRule, rets []retention, err error) {
	if len(raw) > maxLifecycleDocBytes {
		return nil, nil, validation("policy document exceeds %d bytes", maxLifecycleDocBytes)
	}

	var doc lifecycleDoc
	if err = json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, validation("policy must be a JSON object with a Rules array")
	}

	if len(doc.Rules) == 0 {
		return nil, nil, validation("policy must contain at least one rule in Rules")
	}

	top, topSet, err := parseRetention(doc.MinIndexRetention, doc.NoMinIndexRetention)
	if err != nil {
		return nil, nil, err
	}

	for i := range doc.Rules {
		r, _, rerr := validateLifecycleRule(&doc.Rules[i], top, topSet)
		if rerr != nil {
			return nil, nil, rerr
		}

		rets = append(rets, r)
	}

	return doc.Rules, rets, nil
}

func validateLifecycleRule(rule *lifecycleRule, top retention, topSet bool) (retention, bool, error) {
	if rule.ResourceType != resourceTypeIndex {
		return retention{}, false, validation("ResourceType must be %q", resourceTypeIndex)
	}

	if err := validateRuleResources(rule.Resource); err != nil {
		return retention{}, false, err
	}

	r, set, err := parseRetention(rule.MinIndexRetention, rule.NoMinIndexRetention)
	if err != nil {
		return retention{}, false, err
	}

	switch {
	case set && topSet:
		return retention{}, false, validation("retention is set both on the policy and on a rule")
	case set:
		return r, true, nil
	case topSet:
		return top, true, nil
	default:
		return retention{}, false, validation("each rule requires MinIndexRetention or NoMinIndexRetention")
	}
}

func validateRuleResources(resources []string) error {
	if len(resources) == 0 {
		return validation("each rule requires at least one Resource")
	}

	for _, res := range resources {
		if !strings.HasPrefix(res, indexResourcePrefix) || strings.Count(res, "/") != 2 {
			return validation("Resource %q must be of the form index/<collection>/<index>", res)
		}
	}

	return nil
}

func validateLifecycleCommon(name, description string) error {
	if len(description) > maxDescriptionLen {
		return validation("description exceeds %d characters", maxDescriptionLen)
	}

	if name == "" {
		return nil
	}

	return validateResourceName(name)
}

// CreateLifecyclePolicy creates a retention lifecycle policy.
func (m *Mock) CreateLifecyclePolicy(_ context.Context, in *driver.CreatePolicyInput) (*driver.Policy, error) {
	if _, err := compactPolicy(in.Policy); err != nil {
		return nil, err
	}

	if err := validateLifecycleCommon(in.Name, in.Description); err != nil {
		return nil, err
	}

	if in.Name == "" {
		return nil, validation("name is required")
	}

	if _, _, err := parseLifecycleDocument(in.Policy); err != nil {
		return nil, err
	}

	return m.createPolicy(m.lifecyclePolicies, validLifecycleTypes, in)
}

// BatchGetLifecyclePolicy returns the named policies and reports unknown ones in errs.
func (m *Mock) BatchGetLifecyclePolicy(
	_ context.Context, ids []driver.LifecyclePolicyIdentifier,
) (details []driver.Policy, errs []driver.LifecyclePolicyError, err error) {
	if len(ids) == 0 || len(ids) > maxBatchIDs {
		return nil, nil, validation("identifiers must contain between 1 and %d items", maxBatchIDs)
	}

	for _, id := range ids {
		if !validLifecycleTypes[id.Type] {
			return nil, nil, validation("invalid policy type: %q", id.Type)
		}

		p, ok := m.lifecyclePolicies.Get(policyKey(id.Type, id.Name))
		if !ok {
			errs = append(errs, driver.LifecyclePolicyError{
				Type: id.Type, Name: id.Name, ErrorCode: errCodeNotFound,
				ErrorMessage: "The specified Lifecycle Policy is not found",
			})

			continue
		}

		details = append(details, copyPolicy(&p))
	}

	return details, errs, nil
}

// ListLifecyclePolicies lists policies of a type, optionally narrowed to those
// whose rules cover any of the given resources.
func (m *Mock) ListLifecyclePolicies(
	_ context.Context, policyType string, resources []string, page driver.Page,
) (policies []driver.Policy, nextToken string, err error) {
	if !validLifecycleTypes[policyType] {
		return nil, "", validation("invalid policy type: %q", policyType)
	}

	if verr := validatePage(page); verr != nil {
		return nil, "", verr
	}

	stored := m.lifecyclePolicies.SortedValues()
	filtered := make([]driver.Policy, 0, len(stored))

	for i := range stored {
		if len(resources) > 0 && !policyCoversAny(&stored[i], resources) {
			continue
		}

		filtered = append(filtered, stored[i])
	}

	start, end, next := paginate(len(filtered), page)

	out := make([]driver.Policy, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, copyPolicy(&filtered[i]))
	}

	return out, next, nil
}

func policyCoversAny(p *driver.Policy, resources []string) bool {
	rules, _, err := parseLifecycleDocument(p.Policy)
	if err != nil {
		return false
	}

	for i := range rules {
		for _, pat := range rules[i].Resource {
			for _, res := range resources {
				if pat == res || globMatch(pat, res) {
					return true
				}
			}
		}
	}

	return false
}

// UpdateLifecyclePolicy updates a lifecycle policy, enforcing policyVersion.
func (m *Mock) UpdateLifecyclePolicy(_ context.Context, in *driver.UpdatePolicyInput) (*driver.Policy, error) {
	if in.Policy != nil {
		if _, err := compactPolicy(in.Policy); err != nil {
			return nil, err
		}
	}

	if !validLifecycleTypes[in.Type] {
		return nil, validation("invalid policy type: %q", in.Type)
	}

	desc := ""
	if in.Description != nil {
		desc = *in.Description
	}

	if err := validateLifecycleCommon("", desc); err != nil {
		return nil, err
	}

	if len(in.Policy) > 0 {
		if _, _, err := parseLifecycleDocument(in.Policy); err != nil {
			return nil, err
		}
	}

	return m.updatePolicy(m.lifecyclePolicies, in)
}

// DeleteLifecyclePolicy deletes a lifecycle policy.
func (m *Mock) DeleteLifecyclePolicy(_ context.Context, policyType, name string) error {
	if !validLifecycleTypes[policyType] {
		return validation("invalid policy type: %q", policyType)
	}

	return m.deletePolicy(m.lifecyclePolicies, policyType, name)
}

var _ driver.TypedLifecyclePolicies = (*Mock)(nil)

// EffectiveLifecyclePolicies implements driver.TypedLifecyclePolicies. Retention
// is the only type there is.
//
//cloudemu:name BatchGetEffectiveLifecyclePolicy
func (m *Mock) EffectiveLifecyclePolicies(
	ctx context.Context, resources []driver.LifecycleResource,
) (details []driver.EffectiveLifecyclePolicy, errs []driver.EffectiveLifecyclePolicyError, err error) {
	names := make([]string, 0, len(resources))

	for _, r := range resources {
		if r.Type != driver.LifecyclePolicyRetention {
			return nil, nil, validation("invalid policy type: %q", r.Type)
		}

		names = append(names, r.Resource)
	}

	return m.BatchGetEffectiveLifecyclePolicy(ctx, names)
}

// BatchGetEffectiveLifecyclePolicy resolves the retention that applies to each
// index resource: across all policies, the rule whose resource pattern is the
// most specific (most literal characters) match wins.
func (m *Mock) BatchGetEffectiveLifecyclePolicy(
	_ context.Context, resources []string,
) (details []driver.EffectiveLifecyclePolicy, errs []driver.EffectiveLifecyclePolicyError, err error) {
	if len(resources) == 0 || len(resources) > maxBatchIDs {
		return nil, nil, validation("resourceIdentifiers must contain between 1 and %d items", maxBatchIDs)
	}

	policies := m.lifecyclePolicies.SortedValues()

	for _, res := range resources {
		eff, ok := effectiveFor(policies, res)
		if !ok {
			errs = append(errs, driver.EffectiveLifecyclePolicyError{
				Type: driver.LifecyclePolicyRetention, Resource: res, ErrorCode: errCodeNotFound,
				ErrorMessage: "No lifecycle policy applies to the specified resource",
			})

			continue
		}

		details = append(details, eff)
	}

	return details, errs, nil
}

func effectiveFor(policies []driver.Policy, resource string) (driver.EffectiveLifecyclePolicy, bool) {
	best := -1
	out := driver.EffectiveLifecyclePolicy{}

	for i := range policies {
		rules, rets, err := parseLifecycleDocument(policies[i].Policy)
		if err != nil {
			continue
		}

		for j := range rules {
			for _, pat := range rules[j].Resource {
				if !globMatch(pat, resource) {
					continue
				}

				if score := len(strings.ReplaceAll(pat, "*", "")); score > best {
					best = score
					out = driver.EffectiveLifecyclePolicy{
						Resource: resource, ResourceType: resourceTypeIndex, Type: driver.LifecyclePolicyRetention,
						PolicyName: policies[i].Name, RetentionPeriod: rets[j].period, NoMinRetentionPeriod: rets[j].indefinite,
					}
				}
			}
		}
	}

	return out, best >= 0
}

// globMatch matches s against a pattern whose only wildcard is '*' (any run of characters).
func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}

	if !strings.HasPrefix(s, parts[0]) {
		return false
	}

	s = s[len(parts[0]):]

	last := parts[len(parts)-1]

	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(s, mid)
		if i < 0 {
			return false
		}

		s = s[i+len(mid):]
	}

	return strings.HasSuffix(s, last)
}
