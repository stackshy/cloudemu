package wafv2

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

func ruleJSON(stmt string) json.RawMessage {
	return json.RawMessage(`[{"Name":"r","Priority":0,"Statement":` + stmt + `}]`)
}

func TestStatementWCU(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cases := []struct {
		name string
		stmt string
		want int64
	}{
		{"label", `{"LabelMatchStatement":{"Scope":"LABEL","Key":"a"}}`, 1},
		{"geo", `{"GeoMatchStatement":{"CountryCodes":["US"]}}`, 1},
		{"asn", `{"AsnMatchStatement":{"AsnList":[1]}}`, 1},
		{"ipset", `{"IPSetReferenceStatement":{"ARN":"x"}}`, 1},
		{"ipset forwarded any", `{"IPSetReferenceStatement":{"ARN":"x","IPSetForwardedIPConfig":{"Position":"ANY"}}}`, 5},
		{"ipset forwarded first", `{"IPSetReferenceStatement":{"ARN":"x","IPSetForwardedIPConfig":{"Position":"FIRST"}}}`, 1},
		{"size", `{"SizeConstraintStatement":{"FieldToMatch":{"Body":{}}}}`, 1},
		{"size json body", `{"SizeConstraintStatement":{"FieldToMatch":{"JsonBody":{}}}}`, 2},
		{"regex", `{"RegexMatchStatement":{"FieldToMatch":{"UriPath":{}}}}`, 3},
		{"regex set", `{"RegexPatternSetReferenceStatement":{"FieldToMatch":{"UriPath":{}}}}`, 25},
		{"xss", `{"XssMatchStatement":{"FieldToMatch":{"UriPath":{}}}}`, 40},
		{"sqli default low", `{"SqliMatchStatement":{"FieldToMatch":{"UriPath":{}}}}`, 20},
		{"sqli high", `{"SqliMatchStatement":{"SensitivityLevel":"HIGH","FieldToMatch":{"UriPath":{}}}}`, 30},
		{"byte exactly", `{"ByteMatchStatement":{"PositionalConstraint":"EXACTLY","FieldToMatch":{"UriPath":{}}}}`, 2},
		{"byte starts", `{"ByteMatchStatement":{"PositionalConstraint":"STARTS_WITH","FieldToMatch":{"UriPath":{}}}}`, 2},
		{"byte ends", `{"ByteMatchStatement":{"PositionalConstraint":"ENDS_WITH","FieldToMatch":{"UriPath":{}}}}`, 2},
		{"byte contains", `{"ByteMatchStatement":{"PositionalConstraint":"CONTAINS","FieldToMatch":{"UriPath":{}}}}`, 10},
		{"byte contains word", `{"ByteMatchStatement":{"PositionalConstraint":"CONTAINS_WORD","FieldToMatch":{"UriPath":{}}}}`, 10},
		{"byte all query args", `{"ByteMatchStatement":{"PositionalConstraint":"EXACTLY","FieldToMatch":{"AllQueryArguments":{}}}}`, 12},
		{"byte json body", `{"ByteMatchStatement":{"PositionalConstraint":"CONTAINS","FieldToMatch":{"JsonBody":{}}}}`, 20},
		{
			"byte two transformations and NONE",
			`{"ByteMatchStatement":{"PositionalConstraint":"EXACTLY","FieldToMatch":{"UriPath":{}},` +
				`"TextTransformations":[{"Priority":0,"Type":"LOWERCASE"},{"Priority":1,"Type":"URL_DECODE"},{"Priority":2,"Type":"NONE"}]}}`,
			22,
		},
		{
			"json body doubles base before transformations",
			`{"RegexMatchStatement":{"FieldToMatch":{"JsonBody":{}},"TextTransformations":[{"Priority":0,"Type":"LOWERCASE"}]}}`,
			16,
		},
		{"rate", `{"RateBasedStatement":{"Limit":100}}`, 2},
		{"rate custom keys", `{"RateBasedStatement":{"CustomKeys":[{"Header":{}},{"Cookie":{}}]}}`, 62},
		{"rate with scope down", `{"RateBasedStatement":{"ScopeDownStatement":{"GeoMatchStatement":{}}}}`, 3},
		{"and", `{"AndStatement":{"Statements":[{"GeoMatchStatement":{}},{"XssMatchStatement":{"FieldToMatch":{"Body":{}}}}]}}`, 41},
		{"or", `{"OrStatement":{"Statements":[{"GeoMatchStatement":{}},{"LabelMatchStatement":{}}]}}`, 2},
		{"not", `{"NotStatement":{"Statement":{"RegexMatchStatement":{"FieldToMatch":{"Body":{}}}}}}`, 3},
		{
			"nested and/or/not",
			`{"AndStatement":{"Statements":[{"NotStatement":{"Statement":{"GeoMatchStatement":{}}}},` +
				`{"OrStatement":{"Statements":[{"LabelMatchStatement":{}},{"RegexMatchStatement":{"FieldToMatch":{"Body":{}}}}]}}]}}`,
			5,
		},
		{"managed common", `{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesCommonRuleSet"}}`, 700},
		{"managed ip reputation", `{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesAmazonIpReputationList"}}`, 25},
		{"managed anti-ddos", `{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesAntiDDoSRuleSet"}}`, 50},
		{"managed api security", `{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesAPISecurityRuleSet"}}`, 500},
		{"managed ai security", `{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesAISecurityRuleSet"}}`, 400},
		{"marketplace group at default", `{"ManagedRuleGroupStatement":{"VendorName":"F5","Name":"F5BotProtectionRuleSet"}}`, 100},
		{"unlisted AWS group at default", `{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesNope"}}`, 100},
		{"non-AWS vendor reusing an AWS name", `{"ManagedRuleGroupStatement":{"VendorName":"Acme","Name":"AWSManagedRulesCommonRuleSet"}}`, 100},
		{
			"managed with scope down",
			`{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesSQLiRuleSet","ScopeDownStatement":{"GeoMatchStatement":{}}}}`,
			201,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.CheckCapacity(ctx, driver.ScopeRegional, ruleJSON(tc.stmt))
			requireNoError(t, err)
			assertEqual(t, tc.want, got)
		})
	}
}

func TestStatementWCUErrors(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cases := map[string]string{
		"byte match without constraint":   `{"ByteMatchStatement":{"FieldToMatch":{"UriPath":{}}}}`,
		"byte match bad constraint":       `{"ByteMatchStatement":{"PositionalConstraint":"NEAR","FieldToMatch":{"UriPath":{}}}}`,
		"managed group missing name":      `{"ManagedRuleGroupStatement":{"VendorName":"AWS"}}`,
		"unknown rule group ref":          `{"RuleGroupReferenceStatement":{"ARN":"arn:aws:wafv2:us-east-1:0:regional/rulegroup/x/y"}}`,
		"nested byte match without field": `{"AndStatement":{"Statements":[{"ByteMatchStatement":{}}]}}`,
	}

	for name, stmt := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := m.CheckCapacity(ctx, driver.ScopeRegional, ruleJSON(stmt)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestWebACLWithUnlistedManagedGroupCreates(t *testing.T) {
	m := newMock()

	acl, err := m.CreateWebACL(context.Background(), driver.CreateWebACLInput{
		Name: "f5", Scope: driver.ScopeRegional,
		Rules: ruleJSON(`{"ManagedRuleGroupStatement":{"VendorName":"F5","Name":"F5BotProtectionRuleSet"}}`),
	})
	requireNoError(t, err)
	assertEqual(t, int64(100), acl.Capacity)
}

func TestRuleGroupReferenceUsesDeclaredCapacity(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	grp, err := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "g", Scope: driver.ScopeRegional, Capacity: 120})
	requireNoError(t, err)

	got, err := m.CheckCapacity(ctx, driver.ScopeRegional, ruleJSON(`{"RuleGroupReferenceStatement":{"ARN":"`+grp.ARN+`"}}`))
	requireNoError(t, err)
	assertEqual(t, int64(120), got)

	// The group's ARN is regional, so a CLOUDFRONT check must reject it.
	if _, err = m.CheckCapacity(ctx, driver.ScopeCloudFront, ruleJSON(`{"RuleGroupReferenceStatement":{"ARN":"`+grp.ARN+`"}}`)); err == nil {
		t.Fatal("cross-scope rule group reference should fail")
	}
}

func TestWebACLCapacityComputedAndLimited(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	acl, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{
		Name: "a", Scope: driver.ScopeRegional,
		Rules: ruleJSON(`{"XssMatchStatement":{"FieldToMatch":{"Body":{}}}}`),
	})
	requireNoError(t, err)
	assertEqual(t, int64(40), acl.Capacity)

	// 700 + 700 + 200 = 1600 is above the 1500 billing threshold but allowed.
	two := json.RawMessage(`[` + strings.Repeat(`{"Name":"m","Priority":0,"Statement":`+
		`{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesCommonRuleSet"}}},`, 2) +
		`{"Name":"k","Priority":1,"Statement":{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesKnownBadInputsRuleSet"}}}]`)

	big, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: "big", Scope: driver.ScopeRegional, Rules: two})
	requireNoError(t, err)
	assertEqual(t, int64(1600), big.Capacity)

	// 8 x 700 = 5600 exceeds the 5000 maximum.
	over := json.RawMessage(`[` + strings.TrimSuffix(strings.Repeat(`{"Name":"m","Priority":0,"Statement":`+
		`{"ManagedRuleGroupStatement":{"VendorName":"AWS","Name":"AWSManagedRulesCommonRuleSet"}}},`, 8), ",") + `]`)

	_, err = m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: "huge", Scope: driver.ScopeRegional, Rules: over})
	if !isException(err, driver.ExLimitsExceeded) {
		t.Fatalf("want WAFLimitsExceededException over 5000, got %v", err)
	}

	got, err := m.GetWebACL(ctx, driver.Ref{Scope: driver.ScopeRegional, ID: acl.ID})
	requireNoError(t, err)

	_, err = m.UpdateWebACL(ctx, driver.UpdateWebACLInput{Scope: driver.ScopeRegional, ID: acl.ID, LockToken: got.LockToken, Rules: over})
	if !isException(err, driver.ExLimitsExceeded) {
		t.Fatalf("update over the limit: want WAFLimitsExceededException, got %v", err)
	}

	after, err := m.GetWebACL(ctx, driver.Ref{Scope: driver.ScopeRegional, ID: acl.ID})
	requireNoError(t, err)
	assertEqual(t, int64(40), after.Capacity)
}

func TestRuleGroupCapacityTooSmall(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	rules := ruleJSON(`{"RegexPatternSetReferenceStatement":{"FieldToMatch":{"Body":{}}}}`)

	_, err := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "small", Scope: driver.ScopeRegional, Capacity: 24, Rules: rules})
	if !isException(err, driver.ExLimitsExceeded) {
		t.Fatalf("want WAFLimitsExceededException for 25 WCU in 24, got %v", err)
	}

	grp, err := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "fits", Scope: driver.ScopeRegional, Capacity: 25, Rules: rules})
	requireNoError(t, err)

	// Capacity is immutable: an update cannot grow past it.
	_, err = m.UpdateRuleGroup(ctx, driver.UpdateRuleGroupInput{
		Scope: driver.ScopeRegional, ID: grp.ID, LockToken: grp.LockToken,
		Rules: ruleJSON(`{"XssMatchStatement":{"FieldToMatch":{"Body":{}}}}`),
	})
	if !isException(err, driver.ExLimitsExceeded) {
		t.Fatalf("update growing past capacity: want WAFLimitsExceededException, got %v", err)
	}

	got, err := m.GetRuleGroup(ctx, driver.Ref{Scope: driver.ScopeRegional, ID: grp.ID})
	requireNoError(t, err)
	assertEqual(t, int64(25), got.Capacity)
}

func isException(err error, ex string) bool {
	return exceptionOf(err) == ex
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, want, got int64) {
	t.Helper()

	if want != got {
		t.Fatalf("want %d, got %d", want, got)
	}
}

func TestAssociateWebACLResourceARNs(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	regional, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: "r", Scope: driver.ScopeRegional})
	requireNoError(t, err)

	cf, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: "c", Scope: driver.ScopeCloudFront})
	requireNoError(t, err)

	valid := []string{
		"arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/my-alb/50dc6c495c0c9188",
		"arn:aws:apigateway:us-east-1::/restapis/abc123/stages/prod",
		"arn:aws:appsync:us-east-1:123456789012:apis/abcdef",
		"arn:aws:cognito-idp:us-east-1:123456789012:userpool/us-east-1_abc",
		"arn:aws:apprunner:us-east-1:123456789012:service/svc/abc",
		"arn:aws:ec2:us-east-1:123456789012:verified-access-instance/vai-123",
		"arn:aws:amplify:us-east-1:123456789012:apps/d1a2b3",
		"arn:aws:amplifygen3:us-east-1:123456789012:app/my-app",
	}

	for _, arn := range valid {
		requireNoError(t, m.AssociateWebACL(ctx, regional.ARN, arn))
	}

	invalid := []string{
		"not-an-arn",
		"arn:aws:cloudfront::123456789012:distribution/E123",
		"arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/net/my-nlb/abc",
		"arn:aws:s3:::bucket",
		"arn:aws:amplify:us-east-1:123456789012:app/my-app",
	}

	for _, arn := range invalid {
		if err := m.AssociateWebACL(ctx, regional.ARN, arn); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("associate %q: want invalid argument, got %v", arn, err)
		}
	}

	err = m.AssociateWebACL(ctx, cf.ARN, valid[0])
	if !isException(err, driver.ExInvalidParameter) {
		t.Fatalf("CLOUDFRONT web ACL association: want WAFInvalidParameterException, got %v", err)
	}
}

func TestIPSetAddressValidation(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cases := []struct {
		version string
		addr    string
		ok      bool
	}{
		{"IPV4", "10.0.0.0/24", true},
		{"IPV4", "1.2.3.4/32", true},
		{"IPV6", "2001:db8::/32", true},
		{"IPV4", "10.0.0.1/24", true},
		{"IPV6", "2001:db8::1/32", true},
		{"IPV4", "0.0.0.0/0", false},
		{"IPV6", "::/0", false},
		{"IPV4", "1.2.3.4", false},
		{"IPV4", "300.1.1.1/8", false},
		{"IPV4", "2001:db8::/32", false},
		{"IPV6", "10.0.0.0/8", false},
	}

	for i, tc := range cases {
		_, err := m.CreateIPSet(ctx, driver.CreateIPSetInput{
			Name: fmt.Sprintf("s%d", i), Scope: driver.ScopeRegional, IPAddressVersion: tc.version, Addresses: []string{tc.addr},
		})
		if tc.ok && err != nil {
			t.Fatalf("%s %s: unexpected error %v", tc.version, tc.addr, err)
		}

		if !tc.ok && !isException(err, driver.ExInvalidParameter) {
			t.Fatalf("%s %s: want WAFInvalidParameterException, got %v", tc.version, tc.addr, err)
		}
	}
}

func TestNameValidationAllResources(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for _, bad := range []string{"has space", "a/b", strings.Repeat("a", 129)} {
		_, e1 := m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: bad, Scope: driver.ScopeRegional})
		_, e2 := m.CreateIPSet(ctx, driver.CreateIPSetInput{Name: bad, Scope: driver.ScopeRegional, IPAddressVersion: "IPV4"})
		_, e3 := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: bad, Scope: driver.ScopeRegional, Capacity: 1})
		_, e4 := m.CreateRegexPatternSet(ctx, driver.CreateRegexPatternSetInput{Name: bad, Scope: driver.ScopeRegional})

		for i, err := range []error{e1, e2, e3, e4} {
			if !isException(err, driver.ExInvalidParameter) {
				t.Fatalf("name %q resource %d: want WAFInvalidParameterException, got %v", bad, i, err)
			}
		}
	}
}
