package wafv2_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awswaf "github.com/aws/aws-sdk-go-v2/service/wafv2"
	waftypes "github.com/aws/aws-sdk-go-v2/service/wafv2/types"
)

func rateRule(name string, priority int32) waftypes.Rule {
	return waftypes.Rule{
		Name: aws.String(name), Priority: priority,
		Statement: &waftypes.Statement{RateBasedStatement: &waftypes.RateBasedStatement{
			Limit: aws.Int64(100), AggregateKeyType: waftypes.RateBasedStatementAggregateKeyTypeIp,
		}},
		Action:           &waftypes.RuleAction{Block: &waftypes.BlockAction{}},
		VisibilityConfig: visConfig(name),
	}
}

func groupRefRule(name string, priority int32, arn string) waftypes.Rule {
	return waftypes.Rule{
		Name: aws.String(name), Priority: priority,
		Statement:        &waftypes.Statement{RuleGroupReferenceStatement: &waftypes.RuleGroupReferenceStatement{ARN: aws.String(arn)}},
		OverrideAction:   &waftypes.OverrideAction{None: &waftypes.NoneAction{}},
		VisibilityConfig: visConfig(name),
	}
}

func createRuleGroup(t *testing.T, c *awswaf.Client, name string, capacity int64, rules []waftypes.Rule) (*waftypes.RuleGroupSummary, error) {
	t.Helper()

	out, err := c.CreateRuleGroup(context.Background(), &awswaf.CreateRuleGroupInput{
		Name: aws.String(name), Scope: waftypes.ScopeRegional, Capacity: aws.Int64(capacity),
		Rules: rules, VisibilityConfig: visConfig(name),
	})
	if err != nil {
		return nil, err
	}

	return out.Summary, nil
}

func createACL(c *awswaf.Client, name string, rules []waftypes.Rule) (*awswaf.CreateWebACLOutput, error) {
	return c.CreateWebACL(context.Background(), &awswaf.CreateWebACLInput{
		Name: aws.String(name), Scope: waftypes.ScopeRegional,
		DefaultAction:    &waftypes.DefaultAction{Allow: &waftypes.AllowAction{}},
		Rules:            rules,
		VisibilityConfig: visConfig(name),
	})
}

func getACL(t *testing.T, c *awswaf.Client, name, id string) *awswaf.GetWebACLOutput {
	t.Helper()

	out, err := c.GetWebACL(context.Background(), &awswaf.GetWebACLInput{
		Name: aws.String(name), Scope: waftypes.ScopeRegional, Id: aws.String(id),
	})
	if err != nil {
		t.Fatalf("GetWebACL: %v", err)
	}

	return out
}

func wantLimitsExceeded(t *testing.T, err error) {
	t.Helper()

	var lim *waftypes.WAFLimitsExceededException
	if !errors.As(err, &lim) {
		t.Fatalf("want WAFLimitsExceededException, got %v", err)
	}
}

func TestSDKWebACLCapacityMatchesCheckCapacity(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	rules := []waftypes.Rule{rateRule("r1", 0), rateRule("r2", 1)}

	check, err := c.CheckCapacity(ctx, &awswaf.CheckCapacityInput{Scope: waftypes.ScopeRegional, Rules: rules})
	if err != nil {
		t.Fatalf("CheckCapacity: %v", err)
	}

	created, err := createACL(c, "acl-cap", rules)
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	got := getACL(t, c, "acl-cap", aws.ToString(created.Summary.Id))
	if got.WebACL.Capacity != check.Capacity || got.WebACL.Capacity != 6 {
		t.Fatalf("web ACL capacity = %d, CheckCapacity = %d, want both 6", got.WebACL.Capacity, check.Capacity)
	}

	empty, err := createACL(c, "acl-empty", nil)
	if err != nil {
		t.Fatalf("CreateWebACL empty: %v", err)
	}

	if got := getACL(t, c, "acl-empty", aws.ToString(empty.Summary.Id)); got.WebACL.Capacity != 0 {
		t.Fatalf("empty web ACL capacity = %d, want 0", got.WebACL.Capacity)
	}
}

func TestSDKWebACLRuleGroupReferenceCountsGroupCapacity(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	grp, err := createRuleGroup(t, c, "grp", 50, []waftypes.Rule{rateRule("g1", 0)})
	if err != nil {
		t.Fatalf("CreateRuleGroup: %v", err)
	}

	rules := []waftypes.Rule{groupRefRule("ref", 0, aws.ToString(grp.ARN)), rateRule("inline", 1)}

	check, err := c.CheckCapacity(ctx, &awswaf.CheckCapacityInput{Scope: waftypes.ScopeRegional, Rules: rules})
	if err != nil {
		t.Fatalf("CheckCapacity: %v", err)
	}

	created, err := createACL(c, "acl-ref", rules)
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	got := getACL(t, c, "acl-ref", aws.ToString(created.Summary.Id))
	if got.WebACL.Capacity != 53 || check.Capacity != 53 {
		t.Fatalf("capacity = %d, CheckCapacity = %d, want 50 (group) + 3 (inline) = 53", got.WebACL.Capacity, check.Capacity)
	}

	_, err = createACL(c, "acl-missing-ref", []waftypes.Rule{
		groupRefRule("ref", 0, "arn:aws:wafv2:us-east-1:000000000000:regional/rulegroup/nope/abc"),
	})

	var nonexistent *waftypes.WAFNonexistentItemException
	if !errors.As(err, &nonexistent) {
		t.Fatalf("want WAFNonexistentItemException for unknown group, got %v", err)
	}
}

func TestSDKWebACLCapacityLimit(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	grp, err := createRuleGroup(t, c, "big", 5000, nil)
	if err != nil {
		t.Fatalf("CreateRuleGroup: %v", err)
	}

	overLimit := []waftypes.Rule{groupRefRule("ref", 0, aws.ToString(grp.ARN)), rateRule("extra", 1)}

	_, err = createACL(c, "acl-over", overLimit)
	wantLimitsExceeded(t, err)

	created, err := createACL(c, "acl-ok", []waftypes.Rule{groupRefRule("ref", 0, aws.ToString(grp.ARN))})
	if err != nil {
		t.Fatalf("CreateWebACL at the 5000 ceiling: %v", err)
	}

	id := aws.ToString(created.Summary.Id)
	got := getACL(t, c, "acl-ok", id)

	_, err = c.UpdateWebACL(ctx, &awswaf.UpdateWebACLInput{
		Name: aws.String("acl-ok"), Scope: waftypes.ScopeRegional, Id: aws.String(id),
		LockToken:        got.LockToken,
		DefaultAction:    got.WebACL.DefaultAction,
		Rules:            overLimit,
		VisibilityConfig: visConfig("acl-ok"),
	})
	wantLimitsExceeded(t, err)

	if after := getACL(t, c, "acl-ok", id); after.WebACL.Capacity != 5000 || len(after.WebACL.Rules) != 1 {
		t.Fatalf("rejected update changed the web ACL: capacity=%d rules=%d", after.WebACL.Capacity, len(after.WebACL.Rules))
	}
}

func TestSDKWebACLUpdateChangesCapacity(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	created, err := createACL(c, "acl-upd", []waftypes.Rule{rateRule("r1", 0)})
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	id := aws.ToString(created.Summary.Id)
	got := getACL(t, c, "acl-upd", id)

	if got.WebACL.Capacity != 3 {
		t.Fatalf("initial capacity = %d, want 3", got.WebACL.Capacity)
	}

	_, err = c.UpdateWebACL(ctx, &awswaf.UpdateWebACLInput{
		Name: aws.String("acl-upd"), Scope: waftypes.ScopeRegional, Id: aws.String(id),
		LockToken:        got.LockToken,
		DefaultAction:    got.WebACL.DefaultAction,
		Rules:            []waftypes.Rule{rateRule("r1", 0), rateRule("r2", 1), rateRule("r3", 2)},
		VisibilityConfig: visConfig("acl-upd"),
	})
	if err != nil {
		t.Fatalf("UpdateWebACL: %v", err)
	}

	if after := getACL(t, c, "acl-upd", id); after.WebACL.Capacity != 9 {
		t.Fatalf("capacity after update = %d, want 9", after.WebACL.Capacity)
	}
}

func TestSDKRuleGroupCapacityEnforced(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	// Two rate-based rules need 6 WCU.
	tooMany := []waftypes.Rule{rateRule("a", 0), rateRule("b", 1)}

	_, err := createRuleGroup(t, c, "small", 5, tooMany)
	wantLimitsExceeded(t, err)

	_, err = createRuleGroup(t, c, "huge", 5001, nil)
	wantLimitsExceeded(t, err)

	grp, err := createRuleGroup(t, c, "fits", 6, tooMany)
	if err != nil {
		t.Fatalf("CreateRuleGroup within capacity: %v", err)
	}

	got, err := c.GetRuleGroup(ctx, &awswaf.GetRuleGroupInput{
		Name: grp.Name, Scope: waftypes.ScopeRegional, Id: grp.Id,
	})
	if err != nil {
		t.Fatalf("GetRuleGroup: %v", err)
	}

	if got.RuleGroup.Capacity == nil || *got.RuleGroup.Capacity != 6 {
		t.Fatalf("rule group capacity = %v, want 6", got.RuleGroup.Capacity)
	}

	rules := append(append([]waftypes.Rule{}, tooMany...), rateRule("c", 2))

	_, err = c.UpdateRuleGroup(ctx, &awswaf.UpdateRuleGroupInput{
		Name: grp.Name, Scope: waftypes.ScopeRegional, Id: grp.Id, LockToken: got.LockToken,
		Rules: rules, VisibilityConfig: visConfig("fits"),
	})
	wantLimitsExceeded(t, err)

	after, err := c.GetRuleGroup(ctx, &awswaf.GetRuleGroupInput{Name: grp.Name, Scope: waftypes.ScopeRegional, Id: grp.Id})
	if err != nil {
		t.Fatalf("GetRuleGroup: %v", err)
	}

	if len(after.RuleGroup.Rules) != 2 || *after.RuleGroup.Capacity != 6 {
		t.Fatalf("rejected update changed the rule group: rules=%d capacity=%d", len(after.RuleGroup.Rules), *after.RuleGroup.Capacity)
	}

}
