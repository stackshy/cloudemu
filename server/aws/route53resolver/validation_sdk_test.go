package route53resolver_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53r "github.com/aws/aws-sdk-go-v2/service/route53resolver"
	r53rtypes "github.com/aws/aws-sdk-go-v2/service/route53resolver/types"
	"github.com/aws/smithy-go"
)

// newOutboundEndpoint creates a valid outbound endpoint and returns its ID.
func newOutboundEndpoint(t *testing.T, client *awsr53r.Client) string {
	t.Helper()

	out, err := client.CreateResolverEndpoint(context.Background(), &awsr53r.CreateResolverEndpointInput{
		CreatorRequestId: aws.String("ep-" + t.Name()),
		Direction:        r53rtypes.ResolverEndpointDirectionOutbound,
		SecurityGroupIds: []string{"sg-1"},
		IpAddresses: []r53rtypes.IpAddressRequest{
			{SubnetId: aws.String("subnet-1")}, {SubnetId: aws.String("subnet-2")},
		},
	})
	require(t, err, "CreateResolverEndpoint")

	return aws.ToString(out.ResolverEndpoint.Id)
}

func wantErrCode(t *testing.T, err error, code string) {
	t.Helper()

	var ae smithy.APIError
	if !errors.As(err, &ae) {
		t.Fatalf("want API error %s, got %v", code, err)
	}

	if ae.ErrorCode() != code {
		t.Fatalf("error code = %s (%s), want %s", ae.ErrorCode(), ae.ErrorMessage(), code)
	}
}

func TestSDKCreateEndpointValidation(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()
	ips := func(n int) []r53rtypes.IpAddressRequest {
		out := make([]r53rtypes.IpAddressRequest, n)
		for i := range out {
			out[i] = r53rtypes.IpAddressRequest{SubnetId: aws.String("subnet-1")}
		}

		return out
	}

	cases := []struct {
		name string
		in   awsr53r.CreateResolverEndpointInput
	}{
		{"zero ips", awsr53r.CreateResolverEndpointInput{Direction: "INBOUND", SecurityGroupIds: []string{"sg"}, IpAddresses: ips(0)}},
		{"one ip", awsr53r.CreateResolverEndpointInput{Direction: "INBOUND", SecurityGroupIds: []string{"sg"}, IpAddresses: ips(1)}},
		{"too many ips", awsr53r.CreateResolverEndpointInput{Direction: "INBOUND", SecurityGroupIds: []string{"sg"}, IpAddresses: ips(21)}},
		{"bad direction", awsr53r.CreateResolverEndpointInput{Direction: "SIDEWAYS", SecurityGroupIds: []string{"sg"}, IpAddresses: ips(2)}},
		{"no security group", awsr53r.CreateResolverEndpointInput{Direction: "INBOUND", SecurityGroupIds: []string{}, IpAddresses: ips(2)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.CreatorRequestId = aws.String("v-" + tc.name)
			_, err := client.CreateResolverEndpoint(ctx, &in)
			wantErrCode(t, err, "InvalidParameterException")
		})
	}
}

func TestSDKCreateRuleValidation(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()
	ep := newOutboundEndpoint(t, client)
	target := []r53rtypes.TargetAddress{{Ip: aws.String("10.0.0.2")}}

	cases := []struct {
		name string
		in   awsr53r.CreateResolverRuleInput
		code string
	}{
		{"forward without targets", awsr53r.CreateResolverRuleInput{RuleType: "FORWARD", DomainName: aws.String("a.com"), ResolverEndpointId: &ep}, "InvalidParameterException"},
		{"bogus type", awsr53r.CreateResolverRuleInput{RuleType: "BOGUS", DomainName: aws.String("a.com"), TargetIps: target}, "InvalidParameterException"},
		{"recursive is resolver-only", awsr53r.CreateResolverRuleInput{RuleType: "RECURSIVE", DomainName: aws.String("a.com")}, "InvalidParameterException"},
		{"unknown endpoint", awsr53r.CreateResolverRuleInput{RuleType: "FORWARD", DomainName: aws.String("a.com"), TargetIps: target, ResolverEndpointId: aws.String("rslvr-out-nope")}, "ResourceNotFoundException"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.CreatorRequestId = aws.String("r-" + tc.name)
			_, err := client.CreateResolverRule(ctx, &in)
			wantErrCode(t, err, tc.code)
		})
	}

	// SYSTEM rules are creatable by users and need no targets.
	if _, err := client.CreateResolverRule(ctx, &awsr53r.CreateResolverRuleInput{
		CreatorRequestId: aws.String("sys"), RuleType: "SYSTEM", DomainName: aws.String("apex.a.com"),
	}); err != nil {
		t.Fatalf("SYSTEM rule: %v", err)
	}
}

func TestSDKQueryLogConfigDestinationMustBeARN(t *testing.T) {
	client := newClient(t)

	_, err := client.CreateResolverQueryLogConfig(context.Background(), &awsr53r.CreateResolverQueryLogConfigInput{
		CreatorRequestId: aws.String("q"), Name: aws.String("q"), DestinationArn: aws.String("not-an-arn"),
	})
	wantErrCode(t, err, "InvalidParameterException")
}

func TestSDKDeleteInUseIsResourceInUse(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()
	ep := newOutboundEndpoint(t, client)

	rule, err := client.CreateResolverRule(ctx, &awsr53r.CreateResolverRuleInput{
		CreatorRequestId: aws.String("r"), RuleType: "FORWARD", DomainName: aws.String("a.com"),
		ResolverEndpointId: &ep, TargetIps: []r53rtypes.TargetAddress{{Ip: aws.String("10.0.0.2")}},
	})
	require(t, err, "CreateResolverRule")

	_, err = client.DeleteResolverEndpoint(ctx, &awsr53r.DeleteResolverEndpointInput{ResolverEndpointId: &ep})
	wantErrCode(t, err, "ResourceInUseException")

	_, err = client.AssociateResolverRule(ctx, &awsr53r.AssociateResolverRuleInput{
		ResolverRuleId: rule.ResolverRule.Id, VPCId: aws.String("vpc-1"),
	})
	require(t, err, "AssociateResolverRule")

	_, err = client.DeleteResolverRule(ctx, &awsr53r.DeleteResolverRuleInput{ResolverRuleId: rule.ResolverRule.Id})
	wantErrCode(t, err, "ResourceInUseException")

	rg, err := client.CreateFirewallRuleGroup(ctx, &awsr53r.CreateFirewallRuleGroupInput{
		CreatorRequestId: aws.String("rg"), Name: aws.String("rg"),
	})
	require(t, err, "CreateFirewallRuleGroup")

	_, err = client.AssociateFirewallRuleGroup(ctx, &awsr53r.AssociateFirewallRuleGroupInput{
		CreatorRequestId: aws.String("a"), FirewallRuleGroupId: rg.FirewallRuleGroup.Id,
		Name: aws.String("a"), Priority: aws.Int32(101), VpcId: aws.String("vpc-1"),
	})
	require(t, err, "AssociateFirewallRuleGroup")

	_, err = client.DeleteFirewallRuleGroup(ctx, &awsr53r.DeleteFirewallRuleGroupInput{FirewallRuleGroupId: rg.FirewallRuleGroup.Id})
	wantErrCode(t, err, "ResourceInUseException")
}

func TestSDKFirewallRulePriorityAndBlockResponse(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	dl1, err := client.CreateFirewallDomainList(ctx, &awsr53r.CreateFirewallDomainListInput{CreatorRequestId: aws.String("d1"), Name: aws.String("d1")})
	require(t, err, "CreateFirewallDomainList")
	dl2, err := client.CreateFirewallDomainList(ctx, &awsr53r.CreateFirewallDomainListInput{CreatorRequestId: aws.String("d2"), Name: aws.String("d2")})
	require(t, err, "CreateFirewallDomainList")
	rg, err := client.CreateFirewallRuleGroup(ctx, &awsr53r.CreateFirewallRuleGroupInput{CreatorRequestId: aws.String("g"), Name: aws.String("g")})
	require(t, err, "CreateFirewallRuleGroup")

	mk := func(dl *awsr53r.CreateFirewallDomainListOutput, prio int32) (*awsr53r.CreateFirewallRuleOutput, error) {
		return client.CreateFirewallRule(ctx, &awsr53r.CreateFirewallRuleInput{
			CreatorRequestId: aws.String("x"), FirewallRuleGroupId: rg.FirewallRuleGroup.Id,
			FirewallDomainListId: dl.FirewallDomainList.Id, Name: aws.String("r"),
			Priority: aws.Int32(prio), Action: r53rtypes.ActionBlock,
		})
	}

	for _, bad := range []int32{0, -5} {
		_, err = mk(dl1, bad)
		wantErrCode(t, err, "ValidationException")
	}

	first, err := mk(dl1, 100)
	require(t, err, "CreateFirewallRule")

	if first.FirewallRule.BlockResponse != r53rtypes.BlockResponseNodata {
		t.Errorf("BlockResponse = %q, want NODATA default for BLOCK", first.FirewallRule.BlockResponse)
	}

	_, err = mk(dl2, 100)
	wantErrCode(t, err, "ValidationException")

	if _, err = mk(dl2, 200); err != nil {
		t.Fatalf("distinct priority: %v", err)
	}

	// Moving a rule onto an occupied priority is rejected; keeping its own is fine.
	upd := func(prio int32) error {
		_, e := client.UpdateFirewallRule(ctx, &awsr53r.UpdateFirewallRuleInput{
			FirewallRuleGroupId: rg.FirewallRuleGroup.Id, FirewallDomainListId: dl2.FirewallDomainList.Id,
			Priority: aws.Int32(prio), Action: r53rtypes.ActionAlert,
		})

		return e
	}

	wantErrCode(t, upd(100), "ValidationException")

	if err = upd(200); err != nil {
		t.Fatalf("update keeping own priority: %v", err)
	}

	_, err = client.BatchUpdateFirewallRule(ctx, &awsr53r.BatchUpdateFirewallRuleInput{
		UpdateFirewallRuleEntries: []r53rtypes.UpdateFirewallRuleEntry{{
			FirewallRuleGroupId: rg.FirewallRuleGroup.Id, FirewallDomainListId: dl2.FirewallDomainList.Id,
			Priority: aws.Int32(100), Action: r53rtypes.ActionAlert,
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "ValidationException") {
		t.Fatalf("batch update onto occupied priority: %v", err)
	}
}
