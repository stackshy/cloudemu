package wafv2

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

const validPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111122223333:root"},` +
	`"Action":["wafv2:CreateWebACL","wafv2:UpdateWebACL","wafv2:PutFirewallManagerRuleGroups"]}]}`

func exceptionOf(err error) string {
	var api *cerrors.Error
	if errors.As(err, &api) {
		return api.Reason
	}

	return ""
}

func TestPutPermissionPolicyARNValidation(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	acct := m.opts.AccountID
	region := m.opts.Region

	grp, _ := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "rg", Scope: driver.ScopeRegional, Capacity: 5})
	cfGrp, _ := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "cfrg", Scope: driver.ScopeCloudFront, Capacity: 5})
	acl, _ := m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: "acl", Scope: driver.ScopeRegional})
	ipset, _ := m.CreateIPSet(ctx, driver.CreateIPSetInput{Name: "ips", Scope: driver.ScopeRegional, IPAddressVersion: "IPV4"})

	tests := []struct {
		name string
		arn  string
		want string
	}{
		{"regional rule group", grp.ARN, ""},
		{"global rule group", cfGrp.ARN, ""},
		{"web ACL ARN", acl.ARN, driver.ExInvalidParameter},
		{"ip set ARN", ipset.ARN, driver.ExInvalidParameter},
		{"garbage", "not-an-arn", driver.ExInvalidParameter},
		{"wrong region", "arn:aws:wafv2:eu-west-9:" + acct + ":regional/rulegroup/rg/abc", driver.ExInvalidParameter},
		{"wrong account", "arn:aws:wafv2:" + region + ":999999999999:regional/rulegroup/rg/abc", driver.ExInvalidParameter},
		{"missing rule group", "arn:aws:wafv2:" + region + ":" + acct + ":regional/rulegroup/none/abc", driver.ExNonexistentItem},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := m.PutPermissionPolicy(ctx, tc.arn, validPolicy)
			if got := exceptionOf(err); got != tc.want {
				t.Fatalf("exception = %q (err %v), want %q", got, err, tc.want)
			}
		})
	}
}

func TestPutPermissionPolicyDocumentValidation(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	grp, _ := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "rg", Scope: driver.ScopeRegional, Capacity: 5})

	acts := `"wafv2:CreateWebACL","wafv2:UpdateWebACL","wafv2:PutFirewallManagerRuleGroups"`
	stmt := func(effect, principal, action, extra string) string {
		return `{"Version":"2012-10-17","Statement":` + `{"Effect":"` + effect + `",` + principal + `"Action":` + action + extra + `}}`
	}
	p := `"Principal":"*",`

	tests := []struct {
		name   string
		policy string
		ok     bool
	}{
		{"three actions, star principal, object statement", stmt("Allow", p, "["+acts+"]", ""), true},
		{"with optional GetRuleGroup", stmt("Allow", p, `[`+acts+`,"wafv2:GetRuleGroup"]`, ""), true},
		{"principal string", stmt("Allow", `"Principal":"111122223333",`, "["+acts+"]", ""), true},
		{"principal array", stmt("Allow", `"Principal":["111122223333"],`, "["+acts+"]", ""), true},
		{"principal AWS list", stmt("Allow", `"Principal":{"AWS":["111122223333"]},`, "["+acts+"]", ""), true},
		{"statement array", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":[` + acts + `]}]}`, true},
		{"omitted UpdateWebACL", stmt("Allow", p, `["wafv2:CreateWebACL","wafv2:PutFirewallManagerRuleGroups"]`, ""), false},
		{"action as single string", stmt("Allow", p, `"wafv2:CreateWebACL"`, ""), false},
		{"extra action", stmt("Allow", p, `[`+acts+`,"wafv2:DeleteWebACL"]`, ""), false},
		{"wildcard action", stmt("Allow", p, `["wafv2:*"]`, ""), false},
		{"wrong-case action", stmt("Allow", p, `["wafv2:createwebacl","wafv2:UpdateWebACL","wafv2:PutFirewallManagerRuleGroups"]`, ""), false},
		{"deny effect", stmt("Deny", p, "["+acts+"]", ""), false},
		{"resource present", stmt("Allow", p, "["+acts+"]", `,"Resource":"*"`), false},
		{"not principal", stmt("Allow", `"NotPrincipal":"x",`, "["+acts+"]", ""), false},
		{"no principal", stmt("Allow", "", "["+acts+"]", ""), false},
		{"wrong version", strings.Replace(stmt("Allow", p, "["+acts+"]", ""), "2012-10-17", "2008-10-17", 1), false},
		{"not json", `nope`, false},
		{"empty statement list", `{"Version":"2012-10-17","Statement":[]}`, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := m.PutPermissionPolicy(ctx, grp.ARN, tc.policy)
			if tc.ok && err != nil {
				t.Fatalf("want ok, got %v", err)
			}

			if !tc.ok && exceptionOf(err) != driver.ExInvalidPermissionPolicy {
				t.Fatalf("want %s, got %v", driver.ExInvalidPermissionPolicy, err)
			}
		})
	}
}

func TestGetSampledRequests(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	m := New(config.NewOptions(config.WithClock(config.NewFakeClock(now))))
	ctx := context.Background()

	acl, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{
		Name: "acl", Scope: driver.ScopeRegional,
		VisibilityConfig: []byte(`{"MetricName":"aclMetric"}`),
		Rules:            []byte(`[{"Name":"r1","VisibilityConfig":{"MetricName":"ruleMetric"}}]`),
	})
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	in := func(mod func(*driver.GetSampledRequestsInput)) driver.GetSampledRequestsInput {
		v := driver.GetSampledRequestsInput{
			WebACLARN: acl.ARN, RuleMetricName: "ruleMetric", Scope: driver.ScopeRegional, MaxItems: 10,
			StartTime: now.Add(-time.Hour), EndTime: now,
		}
		mod(&v)

		return v
	}

	tests := []struct {
		name string
		in   driver.GetSampledRequestsInput
		want string
	}{
		{"rule metric", in(func(*driver.GetSampledRequestsInput) {}), ""},
		{"acl metric", in(func(v *driver.GetSampledRequestsInput) { v.RuleMetricName = "aclMetric" }), ""},
		{"default action", in(func(v *driver.GetSampledRequestsInput) { v.RuleMetricName = "Default_Action" }), ""},
		{"max items 0", in(func(v *driver.GetSampledRequestsInput) { v.MaxItems = 0 }), driver.ExInvalidParameter},
		{"max items 501", in(func(v *driver.GetSampledRequestsInput) { v.MaxItems = 501 }), driver.ExInvalidParameter},
		{"max items 500", in(func(v *driver.GetSampledRequestsInput) { v.MaxItems = 500 }), ""},
		{"window over 3h", in(func(v *driver.GetSampledRequestsInput) { v.StartTime = now.Add(-3*time.Hour - time.Minute) }), driver.ExInvalidParameter},
		{"start not before end", in(func(v *driver.GetSampledRequestsInput) { v.StartTime = now }), driver.ExInvalidParameter},
		{"scope mismatch", in(func(v *driver.GetSampledRequestsInput) { v.Scope = driver.ScopeCloudFront }), driver.ExInvalidParameter},
		{"unknown metric", in(func(v *driver.GetSampledRequestsInput) { v.RuleMetricName = "nope" }), driver.ExNonexistentItem},
		{"missing acl", in(func(v *driver.GetSampledRequestsInput) { v.WebACLARN += "x" }), driver.ExNonexistentItem},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.GetSampledRequests(ctx, tc.in)
			if got := exceptionOf(err); got != tc.want {
				t.Fatalf("exception = %q (err %v), want %q", got, err, tc.want)
			}
		})
	}

	t.Run("start before 3h ago is clamped", func(t *testing.T) {
		out, err := m.GetSampledRequests(ctx, in(func(v *driver.GetSampledRequestsInput) {
			v.StartTime = now.Add(-4 * time.Hour)
			v.EndTime = now.Add(-90 * time.Minute)
		}))
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if want := now.Add(-3 * time.Hour); !out.StartTime.Equal(want) || out.PopulationSize != 0 {
			t.Fatalf("start = %v pop = %d, want %v / 0", out.StartTime, out.PopulationSize, want)
		}
	})
}
