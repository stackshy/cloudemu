package wafv2

import (
	"encoding/json"
	"strings"
)

// WCU costs from the AWS WAF developer guide, "Web ACL capacity units (WCUs)"
// and the per-statement pages under "Rule statements".
const (
	wcuLabelMatch     = 1
	wcuGeoMatch       = 1
	wcuASNMatch       = 1
	wcuIPSetReference = 1
	// wcuForwardedIPAny is added to an IP set statement that reads a forwarded
	// IP header with position ANY.
	wcuForwardedIPAny = 4
	wcuSizeConstraint = 1
	wcuRegexMatch     = 3
	wcuRegexSet       = 25
	wcuSQLiLow        = 20
	wcuSQLiHigh       = 30
	wcuXSS            = 40
	wcuByteExact      = 2
	wcuByteContains   = 10
	wcuRateBase       = 2
	wcuRateCustomKey  = 30

	// wcuTransformation is added per text transformation other than NONE.
	wcuTransformation = 10
	// wcuAllQueryArgs is added when the request component is all query arguments.
	wcuAllQueryArgs = 10
	// wcuJSONBodyFactor multiplies the base cost for the JSON body component.
	wcuJSONBodyFactor = 2
)

const (
	vendorAWS = "AWS"

	// wcuUnlistedManagedGroup prices a managed rule group missing from
	// managedGroupWCU. The emulator has no marketplace subscription or group
	// catalog model, and AWS adds groups faster than the table is updated, so an
	// unlisted AWS group or a Marketplace vendor group (F5, Fortinet, ...) is
	// accepted at this default instead of failing, keeping existing configs
	// working. Real WAF would charge the group's own declared capacity.
	wcuUnlistedManagedGroup = 100

	positionAny = "ANY"
	sensHigh    = "HIGH"
	transNone   = "NONE"
)

// managedGroupWCU is the fixed capacity of each AWS managed rule group, from the
// "AWS Managed Rules rule groups list" pages of the developer guide.
//
//nolint:gochecknoglobals // read-only lookup table of documented capacities.
var managedGroupWCU = map[string]int64{
	"AWSManagedRulesCommonRuleSet":          700,
	"AWSManagedRulesAdminProtectionRuleSet": 100,
	"AWSManagedRulesKnownBadInputsRuleSet":  200,
	"AWSManagedRulesSQLiRuleSet":            200,
	"AWSManagedRulesLinuxRuleSet":           200,
	"AWSManagedRulesUnixRuleSet":            100,
	"AWSManagedRulesWindowsRuleSet":         200,
	"AWSManagedRulesPHPRuleSet":             100,
	"AWSManagedRulesWordPressRuleSet":       100,
	"AWSManagedRulesAmazonIpReputationList": 25,
	"AWSManagedRulesAnonymousIpList":        50,
	"AWSManagedRulesBotControlRuleSet":      50,
	"AWSManagedRulesATPRuleSet":             50,
	"AWSManagedRulesACFPRuleSet":            50,
	"AWSManagedRulesAntiDDoSRuleSet":        50,
	"AWSManagedRulesAPISecurityRuleSet":     500,
	"AWSManagedRulesAISecurityRuleSet":      400,
}

// wcuStatement is the subset of a WAFv2 Statement needed to price it.
type wcuStatement struct {
	ByteMatch    *wcuMatch      `json:"ByteMatchStatement"`
	RegexMatch   *wcuMatch      `json:"RegexMatchStatement"`
	RegexSet     *wcuMatch      `json:"RegexPatternSetReferenceStatement"`
	SQLi         *wcuMatch      `json:"SqliMatchStatement"`
	XSS          *wcuMatch      `json:"XssMatchStatement"`
	Size         *wcuMatch      `json:"SizeConstraintStatement"`
	Geo          *wcuForwarded  `json:"GeoMatchStatement"`
	ASN          *wcuForwarded  `json:"AsnMatchStatement"`
	IPSet        *wcuIPSet      `json:"IPSetReferenceStatement"`
	Label        *struct{}      `json:"LabelMatchStatement"`
	Rate         *wcuRate       `json:"RateBasedStatement"`
	And          *wcuList       `json:"AndStatement"`
	Or           *wcuList       `json:"OrStatement"`
	Not          *wcuNot        `json:"NotStatement"`
	RuleGroupRef *wcuARNRef     `json:"RuleGroupReferenceStatement"`
	Managed      *wcuManagedRef `json:"ManagedRuleGroupStatement"`
}

type wcuMatch struct {
	PositionalConstraint string                  `json:"PositionalConstraint"`
	SensitivityLevel     string                  `json:"SensitivityLevel"`
	FieldToMatch         map[string]*struct{}    `json:"FieldToMatch"`
	TextTransformations  []struct{ Type string } `json:"TextTransformations"`
}

type wcuForwarded struct {
	ForwardedIPConfig *struct{ Position string } `json:"ForwardedIPConfig"`
}

type wcuIPSet struct {
	ForwardedIPConfig *struct{ Position string } `json:"IPSetForwardedIPConfig"`
}

type wcuRate struct {
	CustomKeys []json.RawMessage `json:"CustomKeys"`
	ScopeDown  *wcuStatement     `json:"ScopeDownStatement"`
}

type wcuList struct {
	Statements []wcuStatement `json:"Statements"`
}

type wcuNot struct {
	Statement *wcuStatement `json:"Statement"`
}

type wcuARNRef struct {
	ARN string `json:"ARN"`
}

type wcuManagedRef struct {
	VendorName string        `json:"VendorName"`
	Name       string        `json:"Name"`
	ScopeDown  *wcuStatement `json:"ScopeDownStatement"`
}

// statementWCU prices one statement, recursing into nested statements. Logical
// statements cost the sum of what they nest; a rule group reference costs the
// group's declared capacity.
func (m *Mock) statementWCU(scope string, s *wcuStatement) (int64, error) {
	switch {
	case s.And != nil:
		return m.sumWCU(scope, s.And.Statements)
	case s.Or != nil:
		return m.sumWCU(scope, s.Or.Statements)
	case s.Not != nil:
		if s.Not.Statement == nil {
			return 0, nil
		}

		return m.statementWCU(scope, s.Not.Statement)
	case s.Rate != nil:
		return m.rateWCU(scope, s.Rate)
	case s.RuleGroupRef != nil:
		return m.ruleGroupRefWCU(scope, s.RuleGroupRef.ARN)
	case s.Managed != nil:
		return m.managedWCU(scope, s.Managed)
	}

	return simpleWCU(s)
}

func (m *Mock) sumWCU(scope string, stmts []wcuStatement) (int64, error) {
	var total int64

	for i := range stmts {
		c, err := m.statementWCU(scope, &stmts[i])
		if err != nil {
			return 0, err
		}

		total += c
	}

	return total, nil
}

func (m *Mock) rateWCU(scope string, r *wcuRate) (int64, error) {
	total := int64(wcuRateBase) + int64(len(r.CustomKeys))*wcuRateCustomKey

	if r.ScopeDown != nil {
		c, err := m.statementWCU(scope, r.ScopeDown)
		if err != nil {
			return 0, err
		}

		total += c
	}

	return total, nil
}

func (m *Mock) ruleGroupRefWCU(scope, arn string) (int64, error) {
	gd, ok := m.ruleGroupByARN(arn)
	if !ok {
		return 0, nonexistent("rule group %q not found", arn)
	}

	gd.mu.RLock()
	defer gd.mu.RUnlock()

	if gd.grp.Scope != scope {
		return 0, invalidParameter("rule group %q is not in scope %s", arn, scope)
	}

	return gd.grp.Capacity, nil
}

func (m *Mock) managedWCU(scope string, g *wcuManagedRef) (int64, error) {
	if g.VendorName == "" || g.Name == "" {
		return 0, invalidParameter("ManagedRuleGroupStatement requires VendorName and Name")
	}

	capacity, ok := managedGroupWCU[g.Name]
	if g.VendorName != vendorAWS || !ok {
		capacity = wcuUnlistedManagedGroup
	}

	if g.ScopeDown != nil {
		c, err := m.statementWCU(scope, g.ScopeDown)
		if err != nil {
			return 0, err
		}

		capacity += c
	}

	return capacity, nil
}

// simpleWCU prices the leaf statements that do not nest anything or read state.
func simpleWCU(s *wcuStatement) (int64, error) {
	if s.ByteMatch != nil {
		base, err := byteMatchBase(s.ByteMatch.PositionalConstraint)
		if err != nil {
			return 0, err
		}

		return s.ByteMatch.cost(base), nil
	}

	if c, ok := inspectingWCU(s); ok {
		return c, nil
	}

	return addressWCU(s), nil
}

// inspectingWCU prices the statements that inspect a request component.
func inspectingWCU(s *wcuStatement) (int64, bool) {
	switch {
	case s.RegexMatch != nil:
		return s.RegexMatch.cost(wcuRegexMatch), true
	case s.RegexSet != nil:
		return s.RegexSet.cost(wcuRegexSet), true
	case s.Size != nil:
		return s.Size.cost(wcuSizeConstraint), true
	case s.XSS != nil:
		return s.XSS.cost(wcuXSS), true
	case s.SQLi != nil:
		base := int64(wcuSQLiLow)
		if strings.EqualFold(s.SQLi.SensitivityLevel, sensHigh) {
			base = wcuSQLiHigh
		}

		return s.SQLi.cost(base), true
	}

	return 0, false
}

// addressWCU prices the label, geo, ASN and IP set statements.
func addressWCU(s *wcuStatement) int64 {
	switch {
	case s.Label != nil:
		return wcuLabelMatch
	case s.Geo != nil:
		return wcuGeoMatch
	case s.ASN != nil:
		return wcuASNMatch
	case s.IPSet != nil:
		if s.IPSet.ForwardedIPConfig != nil && strings.EqualFold(s.IPSet.ForwardedIPConfig.Position, positionAny) {
			return wcuIPSetReference + wcuForwardedIPAny
		}

		return wcuIPSetReference
	}

	return 0
}

func byteMatchBase(constraint string) (int64, error) {
	switch constraint {
	case "EXACTLY", "STARTS_WITH", "ENDS_WITH":
		return wcuByteExact, nil
	case "CONTAINS", "CONTAINS_WORD":
		return wcuByteContains, nil
	default:
		return 0, invalidParameter("PositionalConstraint %q must be EXACTLY, STARTS_WITH, ENDS_WITH, CONTAINS or CONTAINS_WORD", constraint)
	}
}

// cost applies the request-component and text-transformation adjustments to a
// statement's base cost: JSON body doubles the base, all query arguments add
// 10, and every transformation other than NONE adds 10.
func (w *wcuMatch) cost(base int64) int64 {
	total := base

	if _, ok := w.FieldToMatch["JsonBody"]; ok {
		total = base * wcuJSONBodyFactor
	}

	if _, ok := w.FieldToMatch["AllQueryArguments"]; ok {
		total += wcuAllQueryArgs
	}

	for _, t := range w.TextTransformations {
		if !strings.EqualFold(t.Type, transNone) {
			total += wcuTransformation
		}
	}

	return total
}
