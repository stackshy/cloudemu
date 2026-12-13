package route53resolver_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53r "github.com/aws/aws-sdk-go-v2/service/route53resolver"
	r53rtypes "github.com/aws/aws-sdk-go-v2/service/route53resolver/types"
)

func seedEndpoints(t *testing.T, client *awsr53r.Client, inbound, outbound int) {
	t.Helper()

	create := func(dir r53rtypes.ResolverEndpointDirection, n int) {
		for i := 0; i < n; i++ {
			_, err := client.CreateResolverEndpoint(context.Background(), &awsr53r.CreateResolverEndpointInput{
				CreatorRequestId: aws.String(fmt.Sprintf("%s-%d", dir, i)),
				Name:             aws.String(fmt.Sprintf("%s-%d", dir, i)),
				Direction:        dir,
				SecurityGroupIds: []string{"sg-1"},
				IpAddresses: []r53rtypes.IpAddressRequest{
					{SubnetId: aws.String("subnet-1")}, {SubnetId: aws.String("subnet-2")},
				},
			})
			if err != nil {
				t.Fatalf("CreateResolverEndpoint: %v", err)
			}
		}
	}

	create(r53rtypes.ResolverEndpointDirectionInbound, inbound)
	create(r53rtypes.ResolverEndpointDirectionOutbound, outbound)
}

func TestSDKListFiltersAndPaging(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()
	seedEndpoints(t, client, 5, 3)

	in := &awsr53r.ListResolverEndpointsInput{
		Filters:    []r53rtypes.Filter{{Name: aws.String("Direction"), Values: []string{"INBOUND"}}},
		MaxResults: aws.Int32(2),
	}

	var seen int

	for pages := 0; pages < 10; pages++ {
		out, err := client.ListResolverEndpoints(ctx, in)
		if err != nil {
			t.Fatalf("ListResolverEndpoints: %v", err)
		}

		if len(out.ResolverEndpoints) > 2 {
			t.Fatalf("page larger than MaxResults: %d", len(out.ResolverEndpoints))
		}

		for _, e := range out.ResolverEndpoints {
			if e.Direction != r53rtypes.ResolverEndpointDirectionInbound {
				t.Fatalf("filter leaked %s", e.Direction)
			}

			seen++
		}

		if out.NextToken == nil {
			break
		}

		in.NextToken = out.NextToken
	}

	if seen != 5 {
		t.Fatalf("saw %d inbound endpoints, want 5", seen)
	}
}

func TestSDKListErrors(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	_, err := client.ListResolverEndpoints(ctx, &awsr53r.ListResolverEndpointsInput{NextToken: aws.String("garbage")})

	var bad *r53rtypes.InvalidNextTokenException
	if !errors.As(err, &bad) {
		t.Fatalf("want InvalidNextTokenException, got %v", err)
	}

	for _, n := range []int32{0, 101} {
		_, err = client.ListResolverEndpoints(ctx, &awsr53r.ListResolverEndpointsInput{MaxResults: aws.Int32(n)})

		var inv *r53rtypes.InvalidParameterException
		if !errors.As(err, &inv) {
			t.Fatalf("MaxResults %d: want InvalidParameterException, got %v", n, err)
		}
	}

	_, err = client.ListResolverRules(ctx, &awsr53r.ListResolverRulesInput{
		Filters: []r53rtypes.Filter{{Name: aws.String("Bogus"), Values: []string{"x"}}},
	})

	var inv *r53rtypes.InvalidParameterException
	if !errors.As(err, &inv) {
		t.Fatalf("unknown filter: want InvalidParameterException, got %v", err)
	}
}

func TestSDKListFirewallRuleTypes(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	all, err := client.ListFirewallRuleTypes(ctx, &awsr53r.ListFirewallRuleTypesInput{})
	if err != nil || len(all.FirewallRuleTypes) == 0 {
		t.Fatalf("ListFirewallRuleTypes: %v %+v", err, all)
	}

	one, err := client.ListFirewallRuleTypes(ctx, &awsr53r.ListFirewallRuleTypesInput{
		RuleType: aws.String("FirewallAdvancedThreatCategory"), MaxResults: aws.Int32(1),
	})
	if err != nil || len(one.FirewallRuleTypes) != 1 {
		t.Fatalf("filtered: %v %+v", err, one)
	}

	if aws.ToString(one.FirewallRuleTypes[0].RuleType) != "FirewallAdvancedThreatCategory" || aws.ToString(one.FirewallRuleTypes[0].Value) == "" {
		t.Fatalf("unexpected definition: %+v", one.FirewallRuleTypes[0])
	}
}

func TestSDKMutationProtectedAssociation(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	rg, err := client.CreateFirewallRuleGroup(ctx, &awsr53r.CreateFirewallRuleGroupInput{
		CreatorRequestId: aws.String("rg"), Name: aws.String("rg"),
	})
	if err != nil {
		t.Fatalf("CreateFirewallRuleGroup: %v", err)
	}

	a, err := client.AssociateFirewallRuleGroup(ctx, &awsr53r.AssociateFirewallRuleGroupInput{
		CreatorRequestId: aws.String("a"), FirewallRuleGroupId: rg.FirewallRuleGroup.Id, Name: aws.String("a"),
		Priority: aws.Int32(101), VpcId: aws.String("vpc-1"), MutationProtection: r53rtypes.MutationProtectionStatusEnabled,
	})
	if err != nil {
		t.Fatalf("AssociateFirewallRuleGroup: %v", err)
	}

	id := a.FirewallRuleGroupAssociation.Id

	_, err = client.DisassociateFirewallRuleGroup(ctx, &awsr53r.DisassociateFirewallRuleGroupInput{FirewallRuleGroupAssociationId: id})

	var conflict *r53rtypes.ConflictException
	if !errors.As(err, &conflict) {
		t.Fatalf("want ConflictException, got %v", err)
	}

	if _, err = client.UpdateFirewallRuleGroupAssociation(ctx, &awsr53r.UpdateFirewallRuleGroupAssociationInput{
		FirewallRuleGroupAssociationId: id, MutationProtection: r53rtypes.MutationProtectionStatusDisabled,
	}); err != nil {
		t.Fatalf("disable: %v", err)
	}

	if _, err = client.DisassociateFirewallRuleGroup(ctx, &awsr53r.DisassociateFirewallRuleGroupInput{FirewallRuleGroupAssociationId: id}); err != nil {
		t.Fatalf("disassociate after disable: %v", err)
	}
}
