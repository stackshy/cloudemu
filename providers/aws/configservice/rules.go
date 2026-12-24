package configservice

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// serviceConformancePacks creates the rules a conformance pack deploys.
const serviceConformancePacks = "config-conforms.amazonaws.com"

// PutConfigRule creates or updates a config rule (upsert semantics matching real
// Config). A new rule is assigned an ARN, ID, and ACTIVE state; its compliance
// starts as INSUFFICIENT_DATA. A managed rule that is evaluated here is then
// evaluated against the recorded resources at once. A rule that belongs to a
// conformance pack can only be changed through the pack.
//
//nolint:gocritic // rule is the driver ConfigRule input, taken by value to match the driver API.
func (m *Mock) PutConfigRule(ctx context.Context, rule driver.ConfigRule) error {
	if err := validateRule(&rule); err != nil {
		return err
	}

	// createMu makes the limit check and the insert one step, and keeps a
	// conformance pack from changing the rule meanwhile.
	m.createMu.Lock()

	if existing, ok := m.rules.Get(rule.ConfigRuleName); ok && existing.packOwned() {
		m.createMu.Unlock()

		return packOwned(rule.ConfigRuleName)
	}

	if !m.rules.Has(rule.ConfigRuleName) && m.rules.Len() >= maxConfigRules {
		m.createMu.Unlock()

		return tagged(driver.ExMaxNumberOfConfigRulesExceeded, failedPreconditionCode,
			"an account supports at most %d config rules", maxConfigRules)
	}

	m.upsertRule(&rule)
	m.createMu.Unlock()

	m.syncResources(ctx)
	m.evaluateRules(ctx, []string{rule.ConfigRuleName}, true)

	return nil
}

func packOwned(name string) error {
	return resourceInUse("the config rule %q belongs to a conformance pack; change the pack instead", name)
}

// packOwned reports whether a conformance pack deployed the rule.
func (rd *ruleData) packOwned() bool {
	rd.mu.RLock()
	defer rd.mu.RUnlock()

	return rd.rule.CreatedBy == serviceConformancePacks
}

// upsertRule stores rule, keeping the identity and results of an existing one.
// The caller holds createMu and has validated the rule.
func (m *Mock) upsertRule(rule *driver.ConfigRule) {
	next := copyRule(rule)
	next.ConfigRuleState = driver.RuleStateActive

	if existing, ok := m.rules.Get(rule.ConfigRuleName); ok {
		existing.mu.Lock()
		defer existing.mu.Unlock()

		next.ConfigRuleArn = existing.rule.ConfigRuleArn
		next.ConfigRuleID = existing.rule.ConfigRuleID
		next.CreatedBy = existing.rule.CreatedBy
		next.Compliance = existing.rule.Compliance
		next.LastSuccessfulEval = existing.rule.LastSuccessfulEval

		// Results of a different check say nothing about the new one.
		if sourceIdentifier(&existing.rule) != sourceIdentifier(&next) {
			existing.evals = nil
			next.Compliance = driver.ComplianceInsufficientData
			next.LastSuccessfulEval = time.Time{}
		}

		existing.rule = next

		return
	}

	next.ConfigRuleID = idgen.GenerateID("config-rule-")
	next.ConfigRuleArn = m.arn("config-rule/" + next.ConfigRuleID)
	next.Compliance = driver.ComplianceInsufficientData
	next.LastSuccessfulEval = time.Time{}

	m.rules.Set(next.ConfigRuleName, &ruleData{rule: next, resultToken: m.issueResultToken(next.ConfigRuleName)})
}

func sourceIdentifier(r *driver.ConfigRule) string {
	if r.Source == nil {
		return ""
	}

	return r.Source.Owner + "/" + r.Source.SourceIdentifier
}

func validateRule(rule *driver.ConfigRule) error {
	if rule.ConfigRuleName == "" {
		return invalidParameter("ConfigRuleName is required")
	}

	if err := validateRuleSource(rule.Source); err != nil {
		return err
	}

	if err := validateMaxExecutionFrequency(rule.MaximumExecutionFrequency); err != nil {
		return err
	}

	return validateInputParameters(rule)
}

// validateRuleSource validates a rule's Source: Owner must be one of the known
// values, and a managed rule requires a SourceIdentifier.
func validateRuleSource(src *driver.RuleSource) error {
	if src == nil || src.Owner == "" {
		return invalidParameter("Source.Owner is required")
	}

	switch src.Owner {
	case ownerAWS:
		if src.SourceIdentifier == "" {
			return invalidParameter("Source.SourceIdentifier is required for AWS-managed rules")
		}
	case "CUSTOM_LAMBDA":
		if src.SourceIdentifier == "" {
			return invalidParameter("Source.SourceIdentifier is required for CUSTOM_LAMBDA rules")
		}
	case "CUSTOM_POLICY":
		// Custom-policy rules carry PolicyText rather than a SourceIdentifier.
	default:
		return invalidParameter("Source.Owner %q is invalid (want AWS, CUSTOM_LAMBDA or CUSTOM_POLICY)", src.Owner)
	}

	return nil
}

// validateMaxExecutionFrequency validates a MaximumExecutionFrequency value if
// present; an empty value is allowed (event-triggered rules).
func validateMaxExecutionFrequency(freq string) error {
	if freq == "" {
		return nil
	}

	switch freq {
	case "One_Hour", "Three_Hours", "Six_Hours", "Twelve_Hours", "TwentyFour_Hours":
		return nil
	default:
		return invalidParameter("MaximumExecutionFrequency %q is invalid", freq)
	}
}

func copyRule(r *driver.ConfigRule) driver.ConfigRule {
	out := *r
	out.Tags = copyTags(r.Tags)

	if r.Scope != nil {
		s := *r.Scope
		s.ComplianceResourceTypes = copyStrings(r.Scope.ComplianceResourceTypes)
		out.Scope = &s
	}

	if r.Source != nil {
		src := *r.Source
		out.Source = &src
	}

	return out
}

func (m *Mock) allRules() []driver.ConfigRule {
	keys := sortedKeys(m.rules.Keys())
	out := make([]driver.ConfigRule, 0, len(keys))

	for _, k := range keys {
		rd, ok := m.rules.Get(k)
		if !ok {
			continue
		}

		rd.mu.RLock()
		out = append(out, copyRule(&rd.rule))
		rd.mu.RUnlock()
	}

	return out
}

// namedRules returns the named rules (all if empty). A named-but-absent rule is
// a NoSuchConfigRuleException.
func (m *Mock) namedRules(names []string) ([]driver.ConfigRule, error) {
	for _, n := range names {
		if !m.rules.Has(n) {
			return nil, noSuchConfigRule(n)
		}
	}

	return filterByNames(m.allRules(), func(r driver.ConfigRule) string { return r.ConfigRuleName }, names), nil
}

// DescribeConfigRules returns the named rules (all if empty), paginated. A
// named-but-absent rule is a NoSuchConfigRuleException. It must not record
// resources: the inventory the recorder reads lists config rules through it.
func (m *Mock) DescribeConfigRules(
	_ context.Context, names []string, page driver.Page,
) ([]driver.ConfigRule, string, error) {
	rules, err := m.namedRules(names)
	if err != nil {
		return nil, "", err
	}

	return paginate(rules, page)
}

// DeleteConfigRule removes a rule and any attached remediation configuration. A
// rule that belongs to a conformance pack is removed with the pack.
func (m *Mock) DeleteConfigRule(_ context.Context, name string) error {
	m.createMu.Lock()
	defer m.createMu.Unlock()

	rd, ok := m.rules.Get(name)
	if !ok {
		return noSuchConfigRule(name)
	}

	if rd.packOwned() {
		return packOwned(name)
	}

	m.removeRule(name)

	return nil
}

// removeRule deletes a rule with everything attached to it. The caller holds
// createMu.
func (m *Mock) removeRule(name string) {
	m.rules.Delete(name)

	// Release the dependent remediation config and exceptions so they aren't
	// orphaned.
	m.remediation.Delete(name)
	m.authMu.Lock()
	delete(m.remExceptions, name)
	m.authMu.Unlock()

	// Drop any result tokens issued for the deleted rule so stale tokens can't be
	// replayed against a recreated same-named rule.
	m.tokenMu.Lock()
	for token, rn := range m.evalTokens {
		if rn == name {
			delete(m.evalTokens, token)
		}
	}
	m.tokenMu.Unlock()
}

// DescribeConfigRuleEvaluationStatus returns per-rule evaluation status (all if
// empty), paginated.
func (m *Mock) DescribeConfigRuleEvaluationStatus(
	_ context.Context, names []string, page driver.Page,
) ([]driver.ConfigRule, string, error) {
	rules, err := m.namedRules(names)
	if err != nil {
		return nil, "", err
	}

	return paginate(rules, page)
}

// StartConfigRulesEvaluation evaluates the named rules against the recorded
// resources. Every named rule also gets a fresh opaque result token, the way
// real Config hands one to a rule's evaluator; results of a rule that is not
// evaluated here arrive through PutEvaluations carrying that token.
func (m *Mock) StartConfigRulesEvaluation(ctx context.Context, names []string) error {
	for _, n := range names {
		if !m.rules.Has(n) {
			return noSuchConfigRule(n)
		}
	}

	for _, n := range names {
		rd, ok := m.rules.Get(n)
		if !ok {
			continue
		}

		token := m.issueResultToken(n)

		rd.mu.Lock()
		rd.resultToken = token
		rd.mu.Unlock()
	}

	if len(names) == 0 {
		return nil
	}

	m.syncResources(ctx)
	m.evaluateRules(ctx, names, true)

	return nil
}

// GetCustomRulePolicy returns the Guard policy text of a custom-policy rule.
func (m *Mock) GetCustomRulePolicy(_ context.Context, ruleName string) (string, error) {
	rd, ok := m.rules.Get(ruleName)
	if !ok {
		return "", noSuchConfigRule(ruleName)
	}

	rd.mu.RLock()
	defer rd.mu.RUnlock()

	if rd.rule.Source != nil {
		return rd.rule.Source.PolicyText, nil
	}

	return "", nil
}
