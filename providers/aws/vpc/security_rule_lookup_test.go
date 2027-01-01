package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func groupWithRules(t *testing.T) (*Mock, string) {
	t.Helper()

	m, ctx := newTestMock(), context.Background()
	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	requireNoError(t, err)
	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "g", Description: "g", VPCID: v.ID})
	requireNoError(t, err)

	in, out := sshRule("sgr-in"), sshRule("sgr-out")
	in.Tags = map[string]string{"env": "prod"}
	requireNoError(t, m.AddIngressRule(ctx, sg.ID, in))
	requireNoError(t, m.AddEgressRule(ctx, sg.ID, out))

	return m, sg.ID
}

func sshRule(id string) driver.SecurityRule {
	return driver.SecurityRule{Protocol: "tcp", FromPort: 22, ToPort: 22, CIDR: "10.0.0.0/8", RuleID: id}
}

func TestAuthorizeSecurityGroupRules(t *testing.T) {
	m, id := groupWithRules(t)
	ctx := context.Background()
	bad, https := sshRule(""), sshRule("sgr-https")
	bad.ToPort = 70000
	https.FromPort, https.ToPort = 443, 443

	for _, egress := range []bool{false, true} {
		err := m.AuthorizeSecurityGroupRules(ctx, id, egress, []driver.SecurityRule{https, sshRule("")})
		if errors.ReasonOf(err) != "InvalidPermission.Duplicate" {
			t.Errorf("duplicate rule: err = %v", err)
		}
	}

	// Every rule is checked on its own before any is compared.
	if err := m.AuthorizeSecurityGroupRules(ctx, id, false, []driver.SecurityRule{sshRule(""), bad}); !errors.IsInvalidArgument(err) {
		t.Errorf("bad port: err = %v, want InvalidArgument", err)
	}

	if err := m.AuthorizeSecurityGroupRules(ctx, "sg-gone", false, []driver.SecurityRule{https}); !errors.IsNotFound(err) {
		t.Errorf("unknown group: err = %v, want NotFound", err)
	}

	// The refused requests added nothing.
	assertError(t, m.CheckSecurityGroupRuleIDs(ctx, id, []string{"sgr-https"}), true)
	requireNoError(t, m.AuthorizeSecurityGroupRules(ctx, id, false, []driver.SecurityRule{https}))
	requireNoError(t, m.CheckSecurityGroupRuleIDs(ctx, id, []string{"sgr-https"}))
}

func TestSecurityGroupRuleIDs(t *testing.T) {
	m, id := groupWithRules(t)
	ctx := context.Background()

	requireNoError(t, m.CheckSecurityGroupRuleIDs(ctx, id, []string{"sgr-out", "sgr-in"}))
	assertError(t, m.CheckSecurityGroupRuleIDs(ctx, id, []string{"sgr-gone"}), true)
	assertError(t, m.CheckSecurityGroupRuleIDs(ctx, "sg-gone", nil), true)

	// One bad id keeps every rule, and an id counts only on its own side.
	for _, ids := range [][]string{{"sgr-in", "sgr-gone"}, {"sgr-out"}} {
		if _, err := m.RevokeSecurityGroupRulesByID(ctx, id, false, ids); !errors.IsNotFound(err) {
			t.Errorf("revoke %v: err = %v, want NotFound", ids, err)
		}
	}

	requireNoError(t, m.CheckSecurityGroupRuleIDs(ctx, id, []string{"sgr-in"}))

	_, err := m.RevokeSecurityGroupRulesByID(ctx, id, false, []string{"sgr-in"})
	requireNoError(t, err)
	assertError(t, m.CheckSecurityGroupRuleIDs(ctx, id, []string{"sgr-in"}), true)
}

func TestSetMatchingRuleDescriptions(t *testing.T) {
	m, id := groupWithRules(t)
	ctx := context.Background()
	want, other := sshRule(""), sshRule("")
	want.Description, other.CIDR = "ssh", "0.0.0.0/0"

	description := func() string {
		rules, err := m.DescribeSecurityGroupRules(ctx, []string{"sgr-out"}, nil)
		requireNoError(t, err)

		return rules[0].Rule.Description
	}

	if err := m.SetMatchingRuleDescriptions(ctx, id, true, []driver.SecurityRule{want, other}); !errors.IsNotFound(err) {
		t.Errorf("unknown rule: err = %v, want NotFound", err)
	}

	assertEqual(t, "", description())
	requireNoError(t, m.SetMatchingRuleDescriptions(ctx, id, true, []driver.SecurityRule{want}))
	assertEqual(t, "ssh", description())
}

func TestModifyNeedsOneTarget(t *testing.T) {
	m, id := groupWithRules(t)
	none := sshRule("")
	none.CIDR = ""

	if err := m.ModifySecurityGroupRule(context.Background(), id, "sgr-in", none); !errors.IsInvalidArgument(err) {
		t.Errorf("no target: err = %v, want InvalidArgument", err)
	}
}

func TestDescribeSecurityGroupRules(t *testing.T) {
	m, id := groupWithRules(t)
	filter := func(name, value string) []driver.DescribeFilter {
		return []driver.DescribeFilter{{Name: name, Values: []string{value}}, {Name: "group-id", Values: []string{id}}}
	}

	for name, tc := range map[string]struct {
		ids     []string
		filters []driver.DescribeFilter
		want    string
	}{
		"tag":           {nil, filter("tag:env", "prod"), "sgr-in"},
		"id":            {[]string{"sgr-out"}, nil, "sgr-out"},
		"id filter":     {nil, filter("security-group-rule-id", "sgr-o*"), "sgr-out"},
		"another group": {[]string{"sgr-out"}, []driver.DescribeFilter{{Name: "group-id", Values: []string{"sg-x"}}}, ""},
	} {
		got, err := m.DescribeSecurityGroupRules(context.Background(), tc.ids, tc.filters)
		requireNoError(t, err)

		if (tc.want == "") != (len(got) == 0) || len(got) > 1 {
			t.Errorf("%s: %d rules, want %q", name, len(got), tc.want)
			continue
		}

		if tc.want != "" && (got[0].Rule.RuleID != tc.want || got[0].Egress != (tc.want == "sgr-out") || got[0].GroupID != id) {
			t.Errorf("%s: got %+v, want %s", name, got[0], tc.want)
		}
	}

	_, err := m.DescribeSecurityGroupRules(context.Background(), nil, []driver.DescribeFilter{{Name: "vpc-id"}})
	assertError(t, err, true)
}

func TestValidateAWSSecurityRuleUpdate(t *testing.T) {
	one, none, two := sshRule(""), sshRule(""), sshRule("")
	none.CIDR, two.IPv6CIDR = "", "::/0"

	requireNoError(t, driver.ValidateAWSSecurityRuleUpdate(&one))
	assertError(t, driver.ValidateAWSSecurityRuleUpdate(&none), true)
	assertError(t, driver.ValidateAWSSecurityRuleUpdate(&two), true)
}
