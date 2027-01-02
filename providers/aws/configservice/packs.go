package configservice

import (
	"context"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// PutConformancePack creates or updates a conformance pack (upsert) and deploys
// the config rules and remediation configurations in its template. Exactly one of
// TemplateBody / TemplateS3URI must be supplied. A template that cannot be
// deployed changes nothing.
//
//nolint:gocritic // pack is the driver ConformancePack input, taken by value to match the driver API.
func (m *Mock) PutConformancePack(ctx context.Context, pack driver.ConformancePack) (string, error) {
	if pack.ConformancePackName == "" {
		return "", invalidParameter("ConformancePackName is required")
	}

	if (pack.TemplateBody == "") == (pack.TemplateS3URI == "") {
		return "", invalidParameter("exactly one of TemplateBody or TemplateS3Uri must be specified")
	}

	if err := validateTemplate(pack.TemplateBody, pack.TemplateS3URI); err != nil {
		return "", err
	}

	if err := validateTags(pack.Tags); err != nil {
		return "", err
	}

	plan, err := m.planPack(ctx, &pack)
	if err != nil {
		return "", err
	}

	stored, err := m.storePack(&pack, plan)
	if err != nil {
		return "", err
	}

	if len(stored.Rules) > 0 {
		m.syncResources(ctx)
		m.evaluateRules(ctx, deployedRules(&stored), true)
	}

	return stored.ConformancePackArn, nil
}

// storePack deploys plan and stores the pack, under createMu so that packs and
// rules change together.
func (m *Mock) storePack(in *driver.ConformancePack, plan *packPlan) (driver.ConformancePack, error) {
	m.createMu.Lock()
	defer m.createMu.Unlock()

	pack := copyPack(in)
	existing, update := m.packs.Get(pack.ConformancePackName)

	switch {
	case update:
		pack.ConformancePackArn = existing.pack.ConformancePackArn
		pack.ConformancePackID = existing.pack.ConformancePackID
		pack.Rules = copyTags(existing.pack.Rules)
	case m.packs.Len() >= maxConformancePacks:
		return pack, tagged(driver.ExMaxNumberOfConformancePacksExceeded, failedPreconditionCode,
			"an account supports at most %d conformance packs", maxConformancePacks)
	default:
		pack.ConformancePackID = idgen.GenerateID("conformance-pack-")
		pack.ConformancePackArn = m.arn("conformance-pack/" + pack.ConformancePackName + "-" + pack.ConformancePackID)
		pack.Rules = nil
	}

	if err := m.deployPlan(&pack, plan); err != nil {
		return pack, err
	}

	pack.State = driver.PackStateCreateComplete
	pack.LastUpdateRequestedTime = m.now()
	pack.LastUpdateCompletedTime = pack.LastUpdateRequestedTime

	if !update {
		m.packs.Set(pack.ConformancePackName, &packData{pack: pack})

		return copyPack(&pack), nil
	}

	err := m.editPack(existing, func(cur *packData) error {
		// Tags are set when the pack is created; TagResource changes them later.
		pack.Tags = copyTags(cur.pack.Tags)
		cur.pack = pack

		return nil
	})

	return copyPack(&pack), err
}

// deployedRules returns the names of the config rules a pack deployed.
func deployedRules(p *driver.ConformancePack) []string {
	out := make([]string, 0, len(p.Rules))
	for _, name := range p.Rules {
		out = append(out, name)
	}

	return sortedKeys(out)
}

// validateTemplate performs a minimal validity check on a conformance-pack /
// org-pack template: an inline TemplateBody must be non-blank and look like JSON
// or YAML; an S3 URI must use the s3:// scheme.
func validateTemplate(templateBody, templateS3URI string) error {
	if templateS3URI != "" {
		if !strings.HasPrefix(templateS3URI, "s3://") {
			return invalidParameter("TemplateS3Uri must be an s3:// URI")
		}

		return nil
	}

	body := strings.TrimSpace(templateBody)
	if body == "" {
		return invalidParameter("TemplateBody must not be blank")
	}

	// A CloudFormation/Guard template is JSON- or YAML-shaped. Reject values that
	// are clearly neither (no structural markers at all).
	if !strings.ContainsAny(body, "{:") {
		return invalidParameter("TemplateBody is not a valid JSON or YAML template")
	}

	return nil
}

func copyPack(p *driver.ConformancePack) driver.ConformancePack {
	out := *p
	out.InputParameters = copyTags(p.InputParameters)
	out.Tags = copyTags(p.Tags)
	out.Rules = copyTags(p.Rules)

	return out
}

// packRules returns the config rules a pack deployed.
func (m *Mock) packRules(p *driver.ConformancePack) []driver.ConfigRule {
	names := deployedRules(p)
	out := make([]driver.ConfigRule, 0, len(names))

	for _, name := range names {
		if rd, ok := m.rules.Get(name); ok {
			out = append(out, copyRule(&rd.rule))
		}
	}

	return out
}

// packEvaluations returns the evaluations of a pack's rules.
func (m *Mock) packEvaluations(p *driver.ConformancePack) []driver.Evaluation {
	var out []driver.Evaluation

	for _, name := range deployedRules(p) {
		if rd, ok := m.rules.Get(name); ok {
			out = append(out, rd.evaluations()...)
		}
	}

	return out
}

// fillCompliance computes a pack's compliance and score. A pack is
// NON_COMPLIANT when any rule is, COMPLIANT when some rule has a result, and
// INSUFFICIENT_DATA when none has. The score is the percentage of compliant
// rule-resource combinations.
func (m *Mock) fillCompliance(p *driver.ConformancePack) {
	p.CompliantRuleCount, p.NonCompliantRuleCount = 0, 0

	rules := m.packRules(p)
	for i := range rules {
		switch rules[i].Compliance {
		case driver.ComplianceCompliant:
			p.CompliantRuleCount++
		case driver.ComplianceNonCompliant:
			p.NonCompliantRuleCount++
		}
	}

	switch {
	case p.NonCompliantRuleCount > 0:
		p.Compliance = driver.ComplianceNonCompliant
	case p.CompliantRuleCount > 0:
		p.Compliance = driver.ComplianceCompliant
	default:
		p.Compliance = driver.ComplianceInsufficientData
	}

	compliant, total := 0, 0

	for _, e := range m.packEvaluations(p) {
		switch e.ComplianceType {
		case driver.ComplianceCompliant:
			compliant++
			total++
		case driver.ComplianceNonCompliant:
			total++
		}
	}

	p.Score = driver.ComplianceInsufficientData

	if total > 0 {
		const percent = 100
		p.Score = strconv.FormatFloat(float64(compliant)*percent/float64(total), 'f', 2, 64)
	}
}

// findPack returns a copy of a pack.
func (m *Mock) findPack(name string) (driver.ConformancePack, error) {
	pd, ok := m.packs.Get(name)
	if !ok {
		return driver.ConformancePack{}, noSuchConformancePack(name)
	}

	return copyPack(&pd.pack), nil
}

func (m *Mock) allPacks() []driver.ConformancePack {
	keys := sortedKeys(m.packs.Keys())
	out := make([]driver.ConformancePack, 0, len(keys))

	for _, k := range keys {
		pd, ok := m.packs.Get(k)
		if !ok {
			continue
		}

		p := copyPack(&pd.pack)
		m.fillCompliance(&p)
		out = append(out, p)
	}

	return out
}

// DescribeConformancePacks returns the named packs (all if empty), paginated.
func (m *Mock) DescribeConformancePacks(
	_ context.Context, names []string, page driver.Page,
) ([]driver.ConformancePack, string, error) {
	for _, n := range names {
		if !m.packs.Has(n) {
			return nil, "", noSuchConformancePack(n)
		}
	}

	filtered := filterByNames(m.allPacks(), func(p driver.ConformancePack) string { return p.ConformancePackName }, names)

	return paginate(filtered, page)
}

// DescribeConformancePackStatus returns the deployment status of the named packs
// that exist (all if empty). Unlike DescribeConformancePacks it has no error for
// an unknown name; clients wait for a deletion by polling for an empty list.
func (m *Mock) DescribeConformancePackStatus(
	_ context.Context, names []string, page driver.Page,
) ([]driver.ConformancePack, string, error) {
	filtered := filterByNames(m.allPacks(), func(p driver.ConformancePack) string { return p.ConformancePackName }, names)

	return paginate(filtered, page)
}

// DeleteConformancePack removes a pack with the rules, remediation
// configurations and evaluation results it deployed.
func (m *Mock) DeleteConformancePack(_ context.Context, name string) error {
	m.createMu.Lock()
	defer m.createMu.Unlock()

	pack, err := m.findPack(name)
	if err != nil {
		return err
	}

	m.packs.Delete(name)

	for _, rule := range deployedRules(&pack) {
		m.removeRule(rule)
	}

	return nil
}

// packHasRules rejects a rule filter that names a rule the pack did not deploy.
func packHasRules(p *driver.ConformancePack, names []string) error {
	deployed := deployedRules(p)

	for _, name := range names {
		if !containsString(deployed, name) {
			return tagged(driver.ExNoSuchConfigRuleInConformancePack, notFoundCode,
				"the conformance pack %q has no config rule %q", p.ConformancePackName, name)
		}
	}

	return nil
}

// matches reports whether value passes a filter list; an empty list passes all.
func matches(want []string, value string) bool {
	return len(want) == 0 || containsString(want, value)
}

// evaluationPasses reports whether an evaluation is in a pack's details: they
// only have the results COMPLIANT and NON_COMPLIANT, and those in the filter.
func evaluationPasses(f *driver.ComplianceFilter, e *driver.Evaluation) bool {
	if e.ComplianceType != driver.ComplianceCompliant && e.ComplianceType != driver.ComplianceNonCompliant {
		return false
	}

	return matches(f.ConfigRuleNames, e.ConfigRuleName) && matches(f.ResourceIDs, e.ComplianceResourceID) &&
		(f.ComplianceType == "" || f.ComplianceType == e.ComplianceType) &&
		(f.ResourceType == "" || f.ResourceType == e.ComplianceResourceType)
}

// GetConformancePackComplianceDetails returns the evaluations of a pack's rules.
func (m *Mock) GetConformancePackComplianceDetails(
	ctx context.Context, name string, page driver.Page,
) ([]driver.Evaluation, string, error) {
	pack, err := m.findPack(name)
	if err != nil {
		return nil, "", err
	}

	f := page.Narrow().Pack
	if len(f.ResourceIDs) > 0 && f.ResourceType == "" {
		return nil, "", invalidParameter("the filter ResourceIds requires ResourceType")
	}

	if err := packHasRules(&pack, f.ConfigRuleNames); err != nil {
		return nil, "", err
	}

	m.syncResources(ctx)

	out := []driver.Evaluation{}

	for _, e := range m.packEvaluations(&pack) {
		if evaluationPasses(&f, &e) {
			out = append(out, e)
		}
	}

	return paginate(out, page)
}

// GetConformancePackComplianceSummary returns the compliance of the named packs
// (all if empty). A named-but-absent pack is a NoSuchConformancePackException.
func (m *Mock) GetConformancePackComplianceSummary(
	ctx context.Context, names []string, page driver.Page,
) ([]driver.ConformancePack, string, error) {
	m.syncResources(ctx)

	return m.DescribeConformancePacks(ctx, names, page)
}

// DescribeConformancePackCompliance returns the compliance of each rule in a
// pack.
func (m *Mock) DescribeConformancePackCompliance(
	ctx context.Context, name string, page driver.Page,
) ([]driver.ConfigRule, string, error) {
	pack, err := m.findPack(name)
	if err != nil {
		return nil, "", err
	}

	f := page.Narrow().Pack
	if err := packHasRules(&pack, f.ConfigRuleNames); err != nil {
		return nil, "", err
	}

	m.syncResources(ctx)

	out := []driver.ConfigRule{}

	rules := m.packRules(&pack)
	for i := range rules {
		if matches(f.ConfigRuleNames, rules[i].ConfigRuleName) &&
			(f.ComplianceType == "" || f.ComplianceType == rules[i].Compliance) {
			out = append(out, rules[i])
		}
	}

	return paginate(out, page)
}

// ListConformancePackComplianceScores returns compliance scores for all packs.
func (m *Mock) ListConformancePackComplianceScores(
	ctx context.Context, page driver.Page,
) ([]driver.ConformancePack, string, error) {
	m.syncResources(ctx)

	return paginate(m.allPacks(), page)
}
