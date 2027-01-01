package configservice

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/yamlconv"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// The resource types a conformance pack template can deploy.
const (
	cfnConfigRule  = "AWS::Config::ConfigRule"
	cfnRemediation = "AWS::Config::RemediationConfiguration"
)

// Documented limits on a pack template.
const (
	maxPackRules        = 130
	maxTemplateBody     = 51200
	maxTemplateS3Object = 300 * 1024
)

// TemplateFetcher reads a pack template from S3.
type TemplateFetcher func(ctx context.Context, bucket, key string) ([]byte, error)

// SetTemplateFetcher wires the reader behind TemplateS3Uri. Unwired, a pack
// created from S3 deploys no rules.
func (m *Mock) SetTemplateFetcher(f TemplateFetcher) {
	m.templates = f
}

// packPlan is what a pack template deploys. Rules and remediations carry the
// rule names the template uses; the pack renames them on deployment.
type packPlan struct {
	rules        []driver.ConfigRule
	remediations []driver.RemediationConfiguration
}

func templateError(format string, args ...any) error {
	return tagged(driver.ExConformancePackTemplateValidation, invalidArgCode, format, args...)
}

// planPack reads and resolves a pack's template.
func (m *Mock) planPack(ctx context.Context, pack *driver.ConformancePack) (*packPlan, error) {
	body, err := m.packTemplate(ctx, pack)
	if err != nil || body == "" {
		return &packPlan{}, err
	}

	top, err := decodePackTemplate(body)
	if err != nil {
		return nil, err
	}

	// A pack without rules is accepted and deploys nothing.
	if res, isMap := top["Resources"].(map[string]any); isMap && len(res) == 0 {
		return &packPlan{}, nil
	}

	doc, err := json.Marshal(top)
	if err != nil {
		return nil, templateError("the template cannot be read: %v", errors.Message(err))
	}

	t, err := cfn.ParseTemplate(string(doc))
	if err != nil {
		return nil, templateError("%v", errors.Message(err))
	}

	return m.resolvePack(pack, t)
}

func (m *Mock) packTemplate(ctx context.Context, pack *driver.ConformancePack) (string, error) {
	if pack.TemplateS3URI == "" {
		if len(pack.TemplateBody) > maxTemplateBody {
			return "", templateError("TemplateBody must be at most %d bytes", maxTemplateBody)
		}

		return pack.TemplateBody, nil
	}

	bucket, key, ok := strings.Cut(strings.TrimPrefix(pack.TemplateS3URI, "s3://"), "/")
	if !ok || bucket == "" || key == "" {
		return "", invalidParameter("TemplateS3Uri must have the form s3://bucket/key")
	}

	if m.templates == nil {
		return "", nil
	}

	data, err := m.templates(ctx, bucket, key)
	if err != nil {
		return "", templateError("the template %s cannot be read: %v", pack.TemplateS3URI, errors.Message(err))
	}

	if len(data) > maxTemplateS3Object {
		return "", templateError("the template object must be at most %d bytes", maxTemplateS3Object)
	}

	// An empty template would drop every rule of the pack.
	if len(bytes.TrimSpace(data)) == 0 {
		return "", templateError("the template %s is empty", pack.TemplateS3URI)
	}

	return string(data), nil
}

// decodePackTemplate decodes a JSON or YAML template and rewrites the parameter
// types only conformance packs have to the CloudFormation type that holds the
// same values.
func decodePackTemplate(body string) (map[string]any, error) {
	var tree any

	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		dec := json.NewDecoder(bytes.NewReader([]byte(body)))
		dec.UseNumber()

		if err := dec.Decode(&tree); err != nil {
			return nil, templateError("the template is not valid JSON: %v", errors.Message(err))
		}

		if _, err := dec.Token(); !stderrors.Is(err, io.EOF) {
			return nil, templateError("the template is not valid JSON: there is content after the template object")
		}
	} else {
		var err error
		if tree, err = yamlconv.Decode([]byte(body), longForm); err != nil {
			return nil, templateError("the template is not valid YAML: %v", errors.Message(err))
		}
	}

	top, ok := tree.(map[string]any)
	if !ok {
		return nil, templateError("the template must be an object")
	}

	params, _ := top["Parameters"].(map[string]any)
	for _, p := range params {
		if def, isMap := p.(map[string]any); isMap {
			def["Type"] = cloudFormationType(def["Type"])
		}
	}

	return top, nil
}

func cloudFormationType(typ any) any {
	switch typ {
	case "int", "double":
		return "Number"
	case "CSV", "boolean", "StringMap":
		return "String"
	default:
		return typ
	}
}

// longForm expands the YAML short form of an intrinsic function.
func longForm(tag string, value any) (any, bool) {
	name := strings.TrimPrefix(tag, "!")

	switch name {
	case "Ref", "Condition":
		return map[string]any{name: value}, true
	default:
		return map[string]any{"Fn::" + name: value}, true
	}
}

// resolvePack binds the parameters and resolves every rule and remediation.
func (m *Mock) resolvePack(pack *driver.ConformancePack, t *cfn.Template) (*packPlan, error) {
	params, err := packParameters(pack, t)
	if err != nil {
		return nil, err
	}

	r := &cfn.Resolver{
		Params: params, Region: m.opts.Region, AccountID: m.opts.AccountID,
		StackName: pack.ConformancePackName, Resources: map[string]cfn.ResolvedResource{},
	}

	t, err = r.Prepare(t)
	if err != nil {
		return nil, templateError("%v", errors.Message(err))
	}

	order, err := cfn.OrderResources(t)
	if err != nil {
		return nil, templateError("%v", errors.Message(err))
	}

	plan := &packPlan{}
	seen := map[string]bool{}

	for _, id := range order {
		res := t.Resources[id]

		props, rErr := r.Resolve(res.Properties)
		if rErr != nil {
			return nil, templateError("resource %s: %v", id, errors.Message(rErr))
		}

		doc, _ := props.(map[string]any)

		switch res.Type {
		case cfnConfigRule:
			name, pErr := plan.addRule(id, doc, seen)
			if pErr != nil {
				return nil, pErr
			}

			r.Resources[id] = cfn.ResolvedResource{RefValue: name}
		case cfnRemediation:
			cfg, pErr := planRemediation(id, doc)
			if pErr != nil {
				return nil, pErr
			}

			plan.remediations = append(plan.remediations, cfg)
		default:
			return nil, templateError("resource %s has the type %s, which a conformance pack does not support", id, res.Type)
		}
	}

	return plan, checkPlan(plan, seen)
}

// addRule plans the config rule of a template resource and returns its name.
// seen holds the names the template uses.
func (p *packPlan) addRule(id string, props map[string]any, seen map[string]bool) (string, error) {
	rule, err := planRule(id, props)
	if err != nil {
		return "", err
	}

	if seen[rule.ConfigRuleName] {
		return "", templateError("the rule name %q is used more than once", rule.ConfigRuleName)
	}

	seen[rule.ConfigRuleName] = true

	p.rules = append(p.rules, rule)

	return rule.ConfigRuleName, nil
}

func checkPlan(plan *packPlan, rules map[string]bool) error {
	if len(plan.rules) > maxPackRules {
		return templateError("a conformance pack supports at most %d rules", maxPackRules)
	}

	for i := range plan.remediations {
		c := &plan.remediations[i]
		if !rules[c.ConfigRuleName] {
			return templateError("a remediation configuration names the rule %q, which is not in the template", c.ConfigRuleName)
		}

		if c.TargetType != remediationTarget {
			return templateError("the remediation configuration of rule %q must have the TargetType %s",
				c.ConfigRuleName, remediationTarget)
		}

		if c.TargetID == "" {
			return templateError("the remediation configuration of rule %q has no TargetId", c.ConfigRuleName)
		}
	}

	return nil
}

// packParameters merges the pack's input parameters over the template defaults.
func packParameters(pack *driver.ConformancePack, t *cfn.Template) (map[string]string, error) {
	for name := range pack.InputParameters {
		if _, ok := t.Parameters[name]; !ok {
			return nil, templateError("the input parameter %q is not declared in the template", name)
		}
	}

	out := make(map[string]string, len(t.Parameters))

	for name := range t.Parameters {
		def := t.Parameters[name]

		v, given := pack.InputParameters[name]
		if !given {
			if def.Default == nil {
				return nil, templateError("the template parameter %q has no value", name)
			}

			v = cfn.Stringify(def.Default)
		}

		if err := cfn.CheckParameterValue(name, &def, v); err != nil {
			return nil, templateError("%v", errors.Message(err))
		}

		out[name] = v
	}

	return out, nil
}

// planRule builds a config rule from resolved AWS::Config::ConfigRule
// properties. A rule without a name takes its logical id.
func planRule(id string, props map[string]any) (driver.ConfigRule, error) {
	rule := driver.ConfigRule{
		ConfigRuleName:            cfn.PropString(props, "ConfigRuleName"),
		Description:               cfn.PropString(props, "Description"),
		MaximumExecutionFrequency: cfn.PropString(props, "MaximumExecutionFrequency"),
	}

	if rule.ConfigRuleName == "" {
		rule.ConfigRuleName = id
	}

	if src, ok := props["Source"].(map[string]any); ok {
		rule.Source = &driver.RuleSource{
			Owner: cfn.PropString(src, "Owner"), SourceIdentifier: cfn.PropString(src, "SourceIdentifier"),
		}

		if policy, isMap := src["CustomPolicyDetails"].(map[string]any); isMap {
			rule.Source.CustomPolicyRuntime = cfn.PropString(policy, "PolicyRuntime")
			rule.Source.PolicyText = cfn.PropString(policy, "PolicyText")
		}
	}

	if scope, ok := props["Scope"].(map[string]any); ok {
		rule.Scope = &driver.RuleScope{
			ComplianceResourceTypes: stringItems(scope["ComplianceResourceTypes"]),
			ComplianceResourceID:    cfn.PropString(scope, "ComplianceResourceId"),
			TagKey:                  cfn.PropString(scope, "TagKey"),
			TagValue:                cfn.PropString(scope, "TagValue"),
		}
	}

	input, err := inputParameters(props["InputParameters"])
	if err != nil {
		return rule, templateError("resource %s: %v", id, errors.Message(err))
	}

	rule.InputParameters = input

	if err := validateRule(&rule); err != nil {
		return rule, templateError("resource %s: %v", id, errors.Message(err))
	}

	return rule, nil
}

// inputParameters renders a template's InputParameters object, or the JSON
// string some templates use, as the document a config rule stores.
func inputParameters(node any) (string, error) {
	switch v := node.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case map[string]any:
		out := make(map[string]any, len(v))

		for k, p := range v {
			switch p.(type) {
			case nil, map[string]any, []any:
				out[k] = p // validateRule decides whether the rule takes it
			default:
				out[k] = cfn.Stringify(p)
			}
		}

		b, err := json.Marshal(out)

		return string(b), err
	default:
		return "", fmt.Errorf("%w: InputParameters must be an object", errTemplate)
	}
}

func stringItems(node any) []string {
	list, _ := node.([]any)
	out := make([]string, 0, len(list))

	for _, v := range list {
		out = append(out, cfn.Stringify(v))
	}

	return out
}

// Documented bounds of the automatic remediation settings.
const (
	maxRemediationAttempts = 25
	maxRetrySeconds        = 2678000
)

// remediationTarget is the one kind of target a remediation can have.
const remediationTarget = "SSM_DOCUMENT"

// boundedInt reads an optional integer property between 1 and limit. A property
// that is not there is 0.
func boundedInt(id string, props map[string]any, name string, limit int64) (int64, error) {
	s := cfn.PropString(props, name)
	if s == "" {
		return 0, nil
	}

	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 1 || n > limit {
		return 0, templateError("resource %s: %s must be a number between 1 and %d", id, name, limit)
	}

	return n, nil
}

func planRemediation(id string, props map[string]any) (driver.RemediationConfiguration, error) {
	cfg := driver.RemediationConfiguration{
		ConfigRuleName:   cfn.PropString(props, "ConfigRuleName"),
		TargetType:       cfn.PropString(props, "TargetType"),
		TargetID:         cfn.PropString(props, "TargetId"),
		TargetVersion:    cfn.PropString(props, "TargetVersion"),
		ResourceType:     cfn.PropString(props, "ResourceType"),
		Automatic:        isTrue(cfn.PropString(props, "Automatic")),
		CreatedByService: serviceConformancePacks,
	}

	attempts, err := boundedInt(id, props, "MaximumAutomaticAttempts", maxRemediationAttempts)
	if err != nil {
		return cfg, err
	}

	cfg.MaximumAutomaticAttempts = int32(attempts) //nolint:gosec // at most maxRemediationAttempts

	cfg.RetryAttemptSeconds, err = boundedInt(id, props, "RetryAttemptSeconds", maxRetrySeconds)
	if err != nil {
		return cfg, err
	}

	if params, ok := props["Parameters"].(map[string]any); ok {
		cfg.Parameters = make(map[string]string, len(params))

		for k, v := range params {
			if b, err := json.Marshal(v); err == nil {
				cfg.Parameters[k] = string(b)
			}
		}
	}

	return cfg, nil
}

// deployPlan makes the config rules of a pack match plan: rules that are new in
// the template are created, kept ones are updated in place, and dropped ones are
// removed. It sets pack.Rules. The caller holds createMu.
func (m *Mock) deployPlan(pack *driver.ConformancePack, plan *packPlan) error {
	deployed, dropped, added := m.matchRules(pack, plan)
	if m.rules.Len()-len(dropped)+added > maxConfigRules {
		return templateError("the pack's rules would exceed the limit of %d config rules", maxConfigRules)
	}

	for name, as := range deployed {
		if pack.Rules[name] != as && m.rules.Has(as) {
			return templateError("the pack cannot deploy the rule %q: a config rule named %q exists", name, as)
		}
	}

	for _, name := range dropped {
		m.removeRule(name)
	}

	for i := range plan.rules {
		rule := plan.rules[i]
		rule.ConfigRuleName = deployed[rule.ConfigRuleName]
		rule.CreatedBy = serviceConformancePacks
		m.upsertRule(&rule)

		// The template replaces the remediation it deployed, not one a user added.
		if cfg, ok := m.remediation.Get(rule.ConfigRuleName); ok && cfg.CreatedByService == serviceConformancePacks {
			m.remediation.Delete(rule.ConfigRuleName)
		}
	}

	for i := range plan.remediations {
		cfg := plan.remediations[i]
		cfg.ConfigRuleName = deployed[cfg.ConfigRuleName]
		cfg.Arn = m.arn("remediation-configuration/" + cfg.ConfigRuleName)
		m.remediation.Set(cfg.ConfigRuleName, &cfg)
	}

	pack.Rules = deployed

	return nil
}

// matchRules pairs the plan's rules with the ones the pack already deployed. It
// returns the deployed name of every rule, the deployed rules the plan drops,
// and how many rules are new.
func (m *Mock) matchRules(
	pack *driver.ConformancePack, plan *packPlan,
) (deployed map[string]string, dropped []string, added int) {
	deployed = make(map[string]string, len(plan.rules))

	for i := range plan.rules {
		name := plan.rules[i].ConfigRuleName

		if was, ok := pack.Rules[name]; ok && m.rules.Has(was) {
			deployed[name] = was
			continue
		}

		deployed[name] = name + "-" + pack.ConformancePackID
		added++
	}

	for name, was := range pack.Rules {
		if _, kept := deployed[name]; !kept {
			dropped = append(dropped, was)
		}
	}

	return deployed, dropped, added
}
