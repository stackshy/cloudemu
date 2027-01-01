package configservice

import (
	"context"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// issueResultToken generates a fresh opaque result token for a rule and records
// the token -> rule-name mapping in the registry, dropping the rule's previous
// token. The caller must not be inside an edit of the rule.
func (m *Mock) issueResultToken(ruleName string) string {
	token := idgen.GenerateID("config-result-token-")

	m.tokenMu.Lock()
	defer m.tokenMu.Unlock()

	m.evalTokens[token] = ruleName

	return token
}

// ResultTokenForRule returns the opaque result token currently issued for a
// rule. It is exported for provider tests (real Config delivers the token to a
// custom rule's Lambda; the SDK never surfaces it) so PutEvaluations can be
// exercised with a valid token.
func (m *Mock) ResultTokenForRule(ruleName string) (string, bool) {
	rd, ok := m.rules.Get(ruleName)
	if !ok {
		return "", false
	}

	if rd.resultToken == "" {
		return "", false
	}

	return rd.resultToken, true
}

// PutEvaluations records evaluations reported by a custom rule and rolls the
// rule's aggregate compliance up from them. The resultToken is a large opaque
// token the emulator issued for a rule (at create time or via
// StartConfigRulesEvaluation); it is never the rule name. An unknown or malformed
// token is an InvalidResultTokenException. Returns any evaluations that failed
// (always empty here). In testMode nothing is persisted (real Config behavior).
func (m *Mock) PutEvaluations(
	ctx context.Context, resultToken string, evals []driver.Evaluation, testMode bool,
) ([]driver.Evaluation, error) {
	if resultToken == "" {
		return nil, invalidResultToken(resultToken)
	}

	m.tokenMu.RLock()
	ruleName, known := m.evalTokens[resultToken]
	m.tokenMu.RUnlock()

	if !known {
		return nil, invalidResultToken(resultToken)
	}

	if err := validateEvaluations(evals); err != nil {
		return nil, err
	}

	if testMode {
		return nil, nil
	}

	rd, ok := m.rules.Get(ruleName)
	if !ok {
		// The rule was deleted after the token was issued.
		return nil, invalidResultToken(resultToken)
	}

	m.publishComplianceChanges(ctx, m.reportEvaluations(rd, evals))

	return nil, nil
}

// reportEvaluations stores evaluations a caller reported for a rule and returns
// the compliance changes they cause. The latest evaluation of a resource
// supersedes the earlier ones; one older than the stored result is ignored.
func (m *Mock) reportEvaluations(rd *ruleData, evals []driver.Evaluation) []complianceChange {
	now := m.now()

	var changes []complianceChange

	_ = m.editRule(rd, func(cur *ruleData) error {
		cur.evals, changes = supersede(cur, evals, now)
		cur.rule.Compliance = rollUpCompliance(cur.evals)
		cur.rule.LastSuccessfulEval = now

		return nil
	})

	return changes
}

// supersede merges reported evaluations into the stored ones of rd and returns
// the result with the compliance changes. It leaves rd as it is.
func supersede(rd *ruleData, evals []driver.Evaluation, now time.Time) (next []driver.Evaluation, changes []complianceChange) {
	next = append([]driver.Evaluation(nil), rd.evals...)

	for i := range evals {
		e := evals[i]
		e.ConfigRuleName = rd.rule.ConfigRuleName

		if e.OrderingTimestamp.IsZero() {
			e.OrderingTimestamp = now
		}

		at := slices.IndexFunc(next, func(o driver.Evaluation) bool { return evaluationKey(&o) == evaluationKey(&e) })

		var old *driver.Evaluation

		switch {
		case at < 0:
			next = append(next, e)
		case e.OrderingTimestamp.Before(next[at].OrderingTimestamp):
			continue
		default:
			o := next[at]
			old, next[at] = &o, e
		}

		if old == nil || old.ComplianceType != e.ComplianceType {
			changes = append(changes, complianceChange{rule: copyRule(&rd.rule), old: old, now: &e})
		}
	}

	return next, changes
}

func evaluationKey(e *driver.Evaluation) string {
	return resourceKey(e.ComplianceResourceType, e.ComplianceResourceID)
}

// evaluateRules evaluates the managed rules among names (all when empty)
// against the recorded resources and publishes the compliance changes. Rules
// that are not evaluated here are left as they are. With refresh every result is
// recorded anew, as an explicit evaluation does; otherwise only changed results
// are, as a configuration change does. The caller must not hold any lock.
func (m *Mock) evaluateRules(ctx context.Context, names []string, refresh bool) {
	// Without a recorder there is nothing to evaluate.
	if m.inventory == nil || m.recorders.Len() == 0 {
		return
	}

	if len(names) == 0 {
		names = m.rules.Keys()
	}

	m.evalMu.Lock()

	items := m.evaluatedItems()
	if len(items) == 0 && !m.recorderStarted() {
		m.evalMu.Unlock()
		return // nothing has been recorded yet, so no rule has been evaluated
	}

	var changes []complianceChange

	for _, name := range sortedKeys(append([]string(nil), names...)) {
		if rd, ok := m.rules.Get(name); ok {
			changes = append(changes, m.evaluateRule(rd, items, refresh)...)
		}
	}

	m.evalMu.Unlock()
	m.publishComplianceChanges(ctx, changes)
}

// recorderStarted reports whether a recorder records or ever did.
func (m *Mock) recorderStarted() bool {
	return slices.ContainsFunc(m.allRecorders(), func(r driver.ConfigurationRecorder) bool {
		return r.Recording || !r.LastStartTime.IsZero()
	})
}

// evaluateRule runs one rule over items. The caller holds evalMu.
func (m *Mock) evaluateRule(rd *ruleData, items []driver.ConfigurationItem, refresh bool) []complianceChange {
	if _, ok := managedRuleFor(&rd.rule); !ok {
		return nil
	}

	now := m.now()

	var changes []complianceChange

	_ = m.editRule(rd, func(cur *ruleData) error {
		results, ok := checkItems(&cur.rule, items, now)
		if !ok {
			return nil
		}

		cur.evals, changes = m.mergeResults(cur, results, refresh)
		cur.rule.Compliance = rollUpCompliance(cur.evals)
		cur.rule.LastSuccessfulEval = now

		return nil
	})

	return changes
}

// checkItems runs a managed rule over items and returns the results by resource.
// ok is false when the rule is not evaluated here.
func checkItems(
	rule *driver.ConfigRule, items []driver.ConfigurationItem, now time.Time,
) (results map[string]driver.Evaluation, ok bool) {
	mr, ok := managedRuleFor(rule)
	if !ok {
		return nil, false
	}

	params, err := ruleParameters(rule.InputParameters)
	if err != nil {
		return nil, false
	}

	results = map[string]driver.Evaluation{}

	for i := range items {
		it := &items[i]
		if !it.Discovered || !containsString(mr.types, it.ResourceType) || !inScope(rule.Scope, it) {
			continue
		}

		if v := mr.check(&ruleInput{item: it, params: params}); v.compliance != "" {
			results[resourceKey(it.ResourceType, it.ResourceID)] = driver.Evaluation{
				ConfigRuleName:         rule.ConfigRuleName,
				ComplianceResourceType: it.ResourceType,
				ComplianceResourceID:   it.ResourceID,
				ComplianceType:         v.compliance,
				Annotation:             v.annotation,
				OrderingTimestamp:      now,
			}
		}
	}

	return results, true
}

// mergeResults combines a rule's stored evaluations with fresh results. A
// NOT_APPLICABLE result is not stored: Config drops the resource from the rule.
// Results a caller reported for resources the recorder never saw are kept. It
// leaves rd as it is.
func (m *Mock) mergeResults(
	rd *ruleData, results map[string]driver.Evaluation, refresh bool,
) (next []driver.Evaluation, changes []complianceChange) {
	old := make(map[string]*driver.Evaluation, len(rd.evals))

	for i := range rd.evals {
		e := &rd.evals[i]
		key := evaluationKey(e)
		old[key] = e

		if _, fresh := results[key]; !fresh && !m.history.Has(key) {
			next = append(next, *e)
		}
	}

	keys := make([]string, 0, len(results))
	for key := range results {
		keys = append(keys, key)
	}

	for _, key := range sortedKeys(keys) {
		e, was := results[key], old[key]
		dropped := e.ComplianceType == driver.ComplianceNotApplicable

		if complianceChanged(was, &e) {
			changes = append(changes, complianceChange{rule: copyRule(&rd.rule), old: copyEvaluation(was), now: &e})
		}

		if dropped {
			continue
		}

		next = append(next, keepUnchanged(was, &e, refresh))
	}

	return next, changes
}

// complianceChanged reports whether a fresh result is news. That a resource never
// evaluated is out of the rule's reach is not.
func complianceChanged(was, fresh *driver.Evaluation) bool {
	if was == nil {
		return fresh.ComplianceType != driver.ComplianceNotApplicable
	}

	return was.ComplianceType != fresh.ComplianceType
}

// keepUnchanged returns the stored evaluation, with its timestamp, when the
// fresh one says the same and no refresh was asked for.
func keepUnchanged(was, fresh *driver.Evaluation, refresh bool) driver.Evaluation {
	if refresh || was == nil || was.ComplianceType != fresh.ComplianceType || was.Annotation != fresh.Annotation {
		return *fresh
	}

	return *was
}

func copyEvaluation(e *driver.Evaluation) *driver.Evaluation {
	if e == nil {
		return nil
	}

	out := *e

	return &out
}

// dropDeletedEvaluations forgets the results of deleted resources in every
// rule, custom ones included. The deletion has been published by now, so the
// resource may exist again: what was reported after the deletion stays then.
func (m *Mock) dropDeletedEvaluations(changes []itemChange) {
	gone := map[string]time.Time{}

	for i := range changes {
		if changes[i].kind == changeDelete {
			gone[resourceKey(changes[i].item.ResourceType, changes[i].item.ResourceID)] = changes[i].item.CaptureTime
		}
	}

	if len(gone) == 0 {
		return
	}

	m.evalMu.Lock()
	defer m.evalMu.Unlock()

	for _, k := range m.rules.Keys() {
		rd, ok := m.rules.Get(k)
		if !ok {
			continue
		}

		isGone := func(e driver.Evaluation) bool {
			key := evaluationKey(&e)
			at, deleted := gone[key]

			return deleted && (!m.resources.Has(key) || !e.OrderingTimestamp.After(at))
		}
		if !slices.ContainsFunc(rd.evals, isGone) {
			continue
		}

		_ = m.editRule(rd, func(cur *ruleData) error {
			cur.evals = slices.DeleteFunc(cur.evals, isGone)
			cur.rule.Compliance = rollUpCompliance(cur.evals)

			return nil
		})
	}
}

// validateEvaluations validates each reported evaluation's ComplianceType.
func validateEvaluations(evals []driver.Evaluation) error {
	for i := range evals {
		if err := validateComplianceType(evals[i].ComplianceType); err != nil {
			return err
		}
	}

	return nil
}

// validateComplianceType rejects a compliance value outside the allowed set.
func validateComplianceType(ct string) error {
	switch ct {
	case driver.ComplianceCompliant, driver.ComplianceNonCompliant,
		driver.ComplianceNotApplicable, driver.ComplianceInsufficientData:
		return nil
	default:
		return invalidParameter("ComplianceType %q is invalid", ct)
	}
}

// rollUpCompliance derives a rule's aggregate compliance from its evaluations:
// any NON_COMPLIANT wins, else COMPLIANT if any compliant. A rule with no
// results, or only NOT_APPLICABLE ones, reports INSUFFICIENT_DATA.
func rollUpCompliance(evals []driver.Evaluation) string {
	hasCompliant := false

	for _, e := range evals {
		switch e.ComplianceType {
		case driver.ComplianceNonCompliant:
			return driver.ComplianceNonCompliant
		case driver.ComplianceCompliant:
			hasCompliant = true
		}
	}

	if hasCompliant {
		return driver.ComplianceCompliant
	}

	return driver.ComplianceInsufficientData
}

// PutExternalEvaluation records the result of a process check. Every other rule
// reports through PutEvaluations.
//
//nolint:gocritic // eval is passed by value to match the driver.Config interface signature.
func (m *Mock) PutExternalEvaluation(ctx context.Context, ruleName string, eval driver.Evaluation) error {
	if err := validateComplianceType(eval.ComplianceType); err != nil {
		return err
	}

	rd, ok := m.rules.Get(ruleName)
	if !ok {
		return noSuchConfigRule(ruleName)
	}

	if src := rd.rule.Source; src == nil || src.Owner != ownerAWS || src.SourceIdentifier != processCheck {
		return notAProcessCheck(ruleName)
	}

	m.publishComplianceChanges(ctx, m.reportEvaluations(rd, []driver.Evaluation{eval}))

	return nil
}

// DeleteEvaluationResults clears a rule's recorded evaluations.
func (m *Mock) DeleteEvaluationResults(_ context.Context, ruleName string) error {
	rd, ok := m.rules.Get(ruleName)
	if !ok {
		return noSuchConfigRule(ruleName)
	}

	_ = m.editRule(rd, func(cur *ruleData) error {
		cur.evals = nil
		cur.rule.Compliance = driver.ComplianceInsufficientData

		return nil
	})

	return nil
}

// DescribeComplianceByConfigRule returns rules with their aggregate compliance,
// optionally only those with one of the given compliance types.
func (m *Mock) DescribeComplianceByConfigRule(
	ctx context.Context, names []string, page driver.Page,
) ([]driver.ConfigRule, string, error) {
	m.syncResources(ctx)

	rules, err := m.namedRules(names)
	if err != nil {
		return nil, "", err
	}

	return paginate(filterByNames(rules, func(r driver.ConfigRule) string { return r.Compliance }, page.Narrow().ComplianceTypes), page)
}

// DescribeComplianceByResource returns the recorded and the evaluated resources
// with their compliance across all rules: NON_COMPLIANT when any rule says so,
// INSUFFICIENT_DATA when no rule has a result.
func (m *Mock) DescribeComplianceByResource(
	ctx context.Context, resourceType, resourceID string, page driver.Page,
) ([]driver.ConfigurationItem, string, error) {
	m.syncResources(ctx)

	evals := map[string][]driver.Evaluation{}

	for _, e := range m.allEvaluations() {
		evals[evaluationKey(&e)] = append(evals[evaluationKey(&e)], e)
	}

	items := m.matchingResources(resourceType, resourceID)
	recorded := make(map[string]bool, len(items))

	for i := range items {
		key := resourceKey(items[i].ResourceType, items[i].ResourceID)
		recorded[key] = true
		items[i].Compliance = rollUpCompliance(evals[key])
	}

	// A custom rule may report on a resource Config does not record.
	for _, key := range sortedEvaluationKeys(evals) {
		e := &evals[key][0]
		if recorded[key] || (resourceType != "" && e.ComplianceResourceType != resourceType) ||
			(resourceID != "" && e.ComplianceResourceID != resourceID) {
			continue
		}

		items = append(items, driver.ConfigurationItem{
			ResourceType: e.ComplianceResourceType, ResourceID: e.ComplianceResourceID,
			Compliance: rollUpCompliance(evals[key]),
		})
	}

	return paginate(filterByNames(items, func(i driver.ConfigurationItem) string { return i.Compliance }, page.Narrow().ComplianceTypes), page)
}

func sortedEvaluationKeys(evals map[string][]driver.Evaluation) []string {
	keys := make([]string, 0, len(evals))
	for k := range evals {
		keys = append(keys, k)
	}

	return sortedKeys(keys)
}

// allEvaluations returns the current evaluations of every rule, in rule order.
func (m *Mock) allEvaluations() []driver.Evaluation {
	var out []driver.Evaluation

	for _, k := range sortedKeys(m.rules.Keys()) {
		if rd, ok := m.rules.Get(k); ok {
			out = append(out, rd.evaluations()...)
		}
	}

	return out
}

// evaluations returns a copy of the rule's evaluations. The rule name is filled
// in for evaluations restored from a snapshot that did not carry it.
func (rd *ruleData) evaluations() []driver.Evaluation {
	out := append([]driver.Evaluation(nil), rd.evals...)
	for i := range out {
		out[i].ConfigRuleName = rd.rule.ConfigRuleName
	}

	return out
}

// withCompliance keeps the evaluations with one of the given compliance types,
// all of them when none is given.
func withCompliance(evals []driver.Evaluation, types []string) []driver.Evaluation {
	out := make([]driver.Evaluation, 0, len(evals))

	for i := range evals {
		if matches(types, evals[i].ComplianceType) {
			out = append(out, evals[i])
		}
	}

	return out
}

// validDetailTypes checks the ComplianceTypes of the detail operations. They
// list results, so INSUFFICIENT_DATA is not one of the values they take.
func validDetailTypes(types []string) error {
	for _, ct := range types {
		switch ct {
		case driver.ComplianceCompliant, driver.ComplianceNonCompliant, driver.ComplianceNotApplicable:
		default:
			return invalidParameter("ComplianceTypes does not take the value %q", ct)
		}
	}

	return nil
}

// GetComplianceDetailsByConfigRule returns the per-resource evaluations recorded
// for a rule, optionally only those with one of the given compliance types.
func (m *Mock) GetComplianceDetailsByConfigRule(
	ctx context.Context, ruleName string, page driver.Page,
) ([]driver.Evaluation, string, error) {
	if err := validDetailTypes(page.Narrow().ComplianceTypes); err != nil {
		return nil, "", err
	}

	m.syncResources(ctx)

	rd, ok := m.rules.Get(ruleName)
	if !ok {
		return nil, "", noSuchConfigRule(ruleName)
	}

	return paginate(withCompliance(rd.evaluations(), page.Narrow().ComplianceTypes), page)
}

// GetComplianceDetailsByResource returns the evaluations of one resource across
// all rules, optionally only those with one of the given compliance types.
func (m *Mock) GetComplianceDetailsByResource(
	ctx context.Context, resourceType, resourceID string, page driver.Page,
) ([]driver.Evaluation, string, error) {
	if err := validDetailTypes(page.Narrow().ComplianceTypes); err != nil {
		return nil, "", err
	}

	m.syncResources(ctx)

	var out []driver.Evaluation

	for _, e := range m.allEvaluations() {
		if e.ComplianceResourceType == resourceType && e.ComplianceResourceID == resourceID {
			out = append(out, e)
		}
	}

	return paginate(withCompliance(out, page.Narrow().ComplianceTypes), page)
}

// GetComplianceSummaryByConfigRule tallies compliant vs non-compliant rules.
func (m *Mock) GetComplianceSummaryByConfigRule(ctx context.Context) (compliant, nonCompliant int32, err error) {
	m.syncResources(ctx)

	rules := m.allRules()
	for i := range rules {
		switch rules[i].Compliance {
		case driver.ComplianceCompliant:
			compliant++
		case driver.ComplianceNonCompliant:
			nonCompliant++
		}
	}

	return compliant, nonCompliant, nil
}

// GetComplianceSummaryByResourceType tallies compliant vs non-compliant
// resources of the given types (all when empty). A resource counts once, as
// non-compliant when any rule says so.
func (m *Mock) GetComplianceSummaryByResourceType(
	ctx context.Context, resourceTypes []string,
) (compliant, nonCompliant int32, err error) {
	m.syncResources(ctx)

	byType := m.complianceByType()
	for t, s := range byType {
		if matches(resourceTypes, t) {
			compliant += s.Compliant
			nonCompliant += s.NonCompliant
		}
	}

	return compliant, nonCompliant, nil
}

// GetComplianceSummariesByResourceType returns one summary per given type, or
// one total without a type when none is given. All of them describe the same
// moment.
//
//cloudemu:name GetComplianceSummaryByResourceType
func (m *Mock) GetComplianceSummariesByResourceType(
	ctx context.Context, resourceTypes []string,
) ([]driver.ComplianceSummary, error) {
	m.syncResources(ctx)

	byType := m.complianceByType()

	if len(resourceTypes) == 0 {
		var all driver.ComplianceSummary

		for _, s := range byType {
			all.Compliant += s.Compliant
			all.NonCompliant += s.NonCompliant
		}

		return []driver.ComplianceSummary{all}, nil
	}

	out := make([]driver.ComplianceSummary, 0, len(resourceTypes))

	for _, t := range resourceTypes {
		s := byType[t]
		s.ResourceType = t
		out = append(out, s)
	}

	return out, nil
}

// complianceByType tallies the evaluated resources of every type.
func (m *Mock) complianceByType() map[string]driver.ComplianceSummary {
	evals := map[string][]driver.Evaluation{}

	for _, e := range m.allEvaluations() {
		evals[evaluationKey(&e)] = append(evals[evaluationKey(&e)], e)
	}

	out := map[string]driver.ComplianceSummary{}

	for _, of := range evals {
		s := out[of[0].ComplianceResourceType]

		switch rollUpCompliance(of) {
		case driver.ComplianceNonCompliant:
			s.NonCompliant++
		case driver.ComplianceCompliant:
			s.Compliant++
		}

		out[of[0].ComplianceResourceType] = s
	}

	return out
}

// StartResourceEvaluation starts an on-demand evaluation, returning a synthesized
// evaluation ID.
func (*Mock) StartResourceEvaluation(_ context.Context, resourceType, _ string) (string, error) {
	if resourceType == "" {
		return "", invalidParameter("resourceType is required")
	}

	return idgen.GenerateID("resource-evaluation-"), nil
}

// GetResourceEvaluationSummary returns a synthesized COMPLIANT summary for an
// evaluation ID.
func (*Mock) GetResourceEvaluationSummary(
	_ context.Context, evaluationID string,
) (status, resourceType string, err error) {
	if evaluationID == "" {
		return "", "", invalidParameter("ResourceEvaluationId is required")
	}

	return "SUCCEEDED", "AWS::EC2::Instance", nil
}

// ListResourceEvaluations returns recorded evaluation IDs (synthesized empty).
func (*Mock) ListResourceEvaluations(_ context.Context, page driver.Page) (ids []string, nextToken string, err error) {
	return paginate([]string{}, page)
}
