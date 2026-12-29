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

func TestCheckNewSecurityGroupRules(t *testing.T) {
	m, id := groupWithRules(t)
	bad, https := sshRule(""), sshRule("")
	bad.ToPort = 70000
	https.FromPort, https.ToPort = 443, 443

	check := func(groupID string, rules ...driver.SecurityRule) error {
		return m.CheckNewSecurityGroupRules(context.Background(), groupID, driver.IngressRules, rules)
	}

	requireNoError(t, check(id, https))
	requireNoError(t, check("sg-gone", sshRule("")))

	if err := check(id, https, sshRule("")); errors.ReasonOf(err) != "InvalidPermission.Duplicate" {
		t.Errorf("duplicate rule: err = %v", err)
	}

	// Every rule is checked on its own before any is compared.
	if err := check(id, sshRule(""), bad); !errors.IsInvalidArgument(err) {
		t.Errorf("bad port: err = %v, want InvalidArgument", err)
	}
}

func TestSecurityGroupRulesByID(t *testing.T) {
	m, id := groupWithRules(t)
	ctx := context.Background()

	for _, tc := range []struct {
		group string
		side  driver.SecurityGroupRuleSide
		ids   []string
		ok    bool
	}{
		{id, driver.AnyRules, []string{"sgr-out", "sgr-in"}, true},
		{id, driver.EgressRules, []string{"sgr-out"}, true},
		{id, driver.EgressRules, []string{"sgr-in"}, false},
		{"sg-gone", driver.AnyRules, nil, false},
	} {
		got, err := m.SecurityGroupRulesByID(ctx, tc.group, tc.side, tc.ids)
		assertError(t, err, !tc.ok)

		for i := range got {
			assertEqual(t, tc.ids[i], got[i].RuleID)
		}
	}
}

func TestMatchingSecurityGroupRule(t *testing.T) {
	m, id := groupWithRules(t)
	want, other := sshRule(""), sshRule("")
	other.CIDR = "0.0.0.0/0"

	got, err := m.MatchingSecurityGroupRule(context.Background(), id, driver.EgressRules, &want)
	requireNoError(t, err)
	assertEqual(t, "sgr-out", got.RuleID)

	if _, err = m.MatchingSecurityGroupRule(context.Background(), id, driver.EgressRules, &other); !errors.IsNotFound(err) {
		t.Errorf("unknown rule: err = %v, want NotFound", err)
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
