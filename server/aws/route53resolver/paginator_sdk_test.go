package route53resolver_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53r "github.com/aws/aws-sdk-go-v2/service/route53resolver"
	r53rtypes "github.com/aws/aws-sdk-go-v2/service/route53resolver/types"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// pagedItems is how many resources a paginator case creates; pages hold two.
const pagedItems = 5

// TestListPaginators walks each Resolver list with the SDK paginator, two
// items a page, and changes the list after the first page: the next page
// starts after the first page's last item, as a keyed token does.
func TestListPaginators(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, c *awsr53r.Client)
	}{
		{"ListResolverEndpoints", pageEndpoints},
		{"ListResolverRules", pageRules},
		{"ListResolverRuleAssociations", pageRuleAssociations},
		{"ListResolverQueryLogConfigs", pageQueryLogConfigs},
		{"ListResolverQueryLogConfigAssociations", pageQueryLogConfigAssociations},
		{"ListResolverConfigs", pageResolverConfigs},
		{"ListResolverDnssecConfigs", pageDnssecConfigs},
		{"ListFirewallDomainLists", pageFirewallDomainLists},
		{"ListFirewallRuleGroups", pageFirewallRuleGroups},
		{"ListFirewallRuleGroupAssociations", pageFirewallRuleGroupAssociations},
		{"ListFirewallConfigs", pageFirewallConfigs},
		{"ListFirewallRules", pageFirewallRules},
		{"ListOutpostResolvers", pageOutpostResolvers},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.run(t, context.Background(), newClient(t)) })
	}
}

func check(t *testing.T, err error, op string) {
	t.Helper()

	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
}

func pageEndpoints(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	seedEndpoints(t, c, pagedItems, 0)

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverEndpointsPaginator(c, &awsr53r.ListResolverEndpointsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListResolverEndpointsOutput) []string {
			ids := make([]string, 0, len(o.ResolverEndpoints))
			for _, e := range o.ResolverEndpoints {
				ids = append(ids, aws.ToString(e.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteResolverEndpoint(ctx, &awsr53r.DeleteResolverEndpointInput{ResolverEndpointId: aws.String(first[0])})
		check(t, err, "DeleteResolverEndpoint")
	})
}

func createRules(t *testing.T, ctx context.Context, c *awsr53r.Client) []string {
	t.Helper()

	endpoint := newOutboundEndpoint(t, c)
	ids := make([]string, 0, pagedItems)

	for i := range pagedItems {
		out, err := c.CreateResolverRule(ctx, &awsr53r.CreateResolverRuleInput{
			CreatorRequestId:   aws.String(fmt.Sprintf("rule-%d", i)),
			Name:               aws.String(fmt.Sprintf("rule-%d", i)),
			RuleType:           r53rtypes.RuleTypeOptionForward,
			DomainName:         aws.String(fmt.Sprintf("d%d.example.com", i)),
			ResolverEndpointId: aws.String(endpoint),
			TargetIps:          []r53rtypes.TargetAddress{{Ip: aws.String("10.0.0.2"), Port: aws.Int32(53)}},
		})
		check(t, err, "CreateResolverRule")

		ids = append(ids, aws.ToString(out.ResolverRule.Id))
	}

	return ids
}

func pageRules(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	createRules(t, ctx, c)

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverRulesPaginator(c, &awsr53r.ListResolverRulesInput{
			MaxResults: aws.Int32(2),
			Filters:    []r53rtypes.Filter{{Name: aws.String("TYPE"), Values: []string{"FORWARD"}}},
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListResolverRulesOutput) []string {
			ids := make([]string, 0, len(o.ResolverRules))
			for _, r := range o.ResolverRules {
				ids = append(ids, aws.ToString(r.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteResolverRule(ctx, &awsr53r.DeleteResolverRuleInput{ResolverRuleId: aws.String(first[0])})
		check(t, err, "DeleteResolverRule")
	})
}

func pageRuleAssociations(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	rule := createRules(t, ctx, c)[0]

	for i := range pagedItems {
		_, err := c.AssociateResolverRule(ctx, &awsr53r.AssociateResolverRuleInput{
			ResolverRuleId: aws.String(rule), VPCId: aws.String(fmt.Sprintf("vpc-%d", i)),
		})
		check(t, err, "AssociateResolverRule")
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverRuleAssociationsPaginator(c, &awsr53r.ListResolverRuleAssociationsInput{
			MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListResolverRuleAssociationsOutput) []string {
			ids := make([]string, 0, len(o.ResolverRuleAssociations))
			for _, a := range o.ResolverRuleAssociations {
				ids = append(ids, aws.ToString(a.VPCId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DisassociateResolverRule(ctx, &awsr53r.DisassociateResolverRuleInput{
			ResolverRuleId: aws.String(rule), VPCId: aws.String(first[0]),
		})
		check(t, err, "DisassociateResolverRule")
	})
}

func createQueryLogConfigs(t *testing.T, ctx context.Context, c *awsr53r.Client) []string {
	t.Helper()

	ids := make([]string, 0, pagedItems)

	for i := range pagedItems {
		out, err := c.CreateResolverQueryLogConfig(ctx, &awsr53r.CreateResolverQueryLogConfigInput{
			CreatorRequestId: aws.String(fmt.Sprintf("qlc-%d", i)),
			Name:             aws.String(fmt.Sprintf("qlc-%d", i)),
			DestinationArn:   aws.String("arn:aws:s3:::my-logs"),
		})
		check(t, err, "CreateResolverQueryLogConfig")

		ids = append(ids, aws.ToString(out.ResolverQueryLogConfig.Id))
	}

	return ids
}

func pageQueryLogConfigs(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	createQueryLogConfigs(t, ctx, c)

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverQueryLogConfigsPaginator(c, &awsr53r.ListResolverQueryLogConfigsInput{
			MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListResolverQueryLogConfigsOutput) []string {
			ids := make([]string, 0, len(o.ResolverQueryLogConfigs))
			for _, q := range o.ResolverQueryLogConfigs {
				ids = append(ids, aws.ToString(q.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteResolverQueryLogConfig(ctx, &awsr53r.DeleteResolverQueryLogConfigInput{
			ResolverQueryLogConfigId: aws.String(first[0]),
		})
		check(t, err, "DeleteResolverQueryLogConfig")
	})
}

func pageQueryLogConfigAssociations(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	qlc := createQueryLogConfigs(t, ctx, c)[0]

	for i := range pagedItems {
		_, err := c.AssociateResolverQueryLogConfig(ctx, &awsr53r.AssociateResolverQueryLogConfigInput{
			ResolverQueryLogConfigId: aws.String(qlc), ResourceId: aws.String(fmt.Sprintf("vpc-%d", i)),
		})
		check(t, err, "AssociateResolverQueryLogConfig")
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverQueryLogConfigAssociationsPaginator(c,
			&awsr53r.ListResolverQueryLogConfigAssociationsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage,
			func(o *awsr53r.ListResolverQueryLogConfigAssociationsOutput) []string {
				ids := make([]string, 0, len(o.ResolverQueryLogConfigAssociations))
				for _, a := range o.ResolverQueryLogConfigAssociations {
					ids = append(ids, aws.ToString(a.ResourceId))
				}

				return ids
			})
	}, func(first []string) {
		_, err := c.DisassociateResolverQueryLogConfig(ctx, &awsr53r.DisassociateResolverQueryLogConfigInput{
			ResolverQueryLogConfigId: aws.String(qlc), ResourceId: aws.String(first[0]),
		})
		check(t, err, "DisassociateResolverQueryLogConfig")
	})
}

// The per-VPC configurations are keyed by the VPC id the caller picks, so the
// change adds one that sorts before every other.
func pageResolverConfigs(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	update := func(vpc string) {
		_, err := c.UpdateResolverConfig(ctx, &awsr53r.UpdateResolverConfigInput{
			ResourceId: aws.String(vpc), AutodefinedReverseFlag: r53rtypes.AutodefinedReverseFlagDisable,
		})
		check(t, err, "UpdateResolverConfig")
	}

	for i := range 2 * pagedItems {
		update(fmt.Sprintf("vpc-%02d", i+1))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverConfigsPaginator(c, &awsr53r.ListResolverConfigsInput{MaxResults: aws.Int32(pagedItems)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListResolverConfigsOutput) []string {
			ids := make([]string, 0, len(o.ResolverConfigs))
			for _, rc := range o.ResolverConfigs {
				ids = append(ids, aws.ToString(rc.ResourceId))
			}

			return ids
		})
	}, func([]string) { update("vpc-00") })
}

func pageDnssecConfigs(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	update := func(vpc string) {
		_, err := c.UpdateResolverDnssecConfig(ctx, &awsr53r.UpdateResolverDnssecConfigInput{
			ResourceId: aws.String(vpc), Validation: r53rtypes.ValidationEnable,
		})
		check(t, err, "UpdateResolverDnssecConfig")
	}

	for i := range pagedItems {
		update(fmt.Sprintf("vpc-%02d", i+1))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListResolverDnssecConfigsPaginator(c, &awsr53r.ListResolverDnssecConfigsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListResolverDnssecConfigsOutput) []string {
			ids := make([]string, 0, len(o.ResolverDnssecConfigs))
			for _, d := range o.ResolverDnssecConfigs {
				ids = append(ids, aws.ToString(d.ResourceId))
			}

			return ids
		})
	}, func([]string) { update("vpc-00") })
}

func pageFirewallConfigs(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	update := func(vpc string) {
		_, err := c.UpdateFirewallConfig(ctx, &awsr53r.UpdateFirewallConfigInput{
			ResourceId: aws.String(vpc), FirewallFailOpen: r53rtypes.FirewallFailOpenStatusEnabled,
		})
		check(t, err, "UpdateFirewallConfig")
	}

	for i := range 2 * pagedItems {
		update(fmt.Sprintf("vpc-%02d", i+1))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListFirewallConfigsPaginator(c, &awsr53r.ListFirewallConfigsInput{MaxResults: aws.Int32(pagedItems)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListFirewallConfigsOutput) []string {
			ids := make([]string, 0, len(o.FirewallConfigs))
			for _, fc := range o.FirewallConfigs {
				ids = append(ids, aws.ToString(fc.ResourceId))
			}

			return ids
		})
	}, func([]string) { update("vpc-00") })
}

func createDomainLists(t *testing.T, ctx context.Context, c *awsr53r.Client) []string {
	t.Helper()

	ids := make([]string, 0, pagedItems)

	for i := range pagedItems {
		out, err := c.CreateFirewallDomainList(ctx, &awsr53r.CreateFirewallDomainListInput{
			CreatorRequestId: aws.String(fmt.Sprintf("dl-%d", i)), Name: aws.String(fmt.Sprintf("dl-%d", i)),
		})
		check(t, err, "CreateFirewallDomainList")

		ids = append(ids, aws.ToString(out.FirewallDomainList.Id))
	}

	return ids
}

func pageFirewallDomainLists(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	createDomainLists(t, ctx, c)

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListFirewallDomainListsPaginator(c, &awsr53r.ListFirewallDomainListsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListFirewallDomainListsOutput) []string {
			ids := make([]string, 0, len(o.FirewallDomainLists))
			for _, d := range o.FirewallDomainLists {
				ids = append(ids, aws.ToString(d.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteFirewallDomainList(ctx, &awsr53r.DeleteFirewallDomainListInput{FirewallDomainListId: aws.String(first[0])})
		check(t, err, "DeleteFirewallDomainList")
	})
}

func createRuleGroups(t *testing.T, ctx context.Context, c *awsr53r.Client) []string {
	t.Helper()

	ids := make([]string, 0, pagedItems)

	for i := range pagedItems {
		out, err := c.CreateFirewallRuleGroup(ctx, &awsr53r.CreateFirewallRuleGroupInput{
			CreatorRequestId: aws.String(fmt.Sprintf("rg-%d", i)), Name: aws.String(fmt.Sprintf("rg-%d", i)),
		})
		check(t, err, "CreateFirewallRuleGroup")

		ids = append(ids, aws.ToString(out.FirewallRuleGroup.Id))
	}

	return ids
}

func pageFirewallRuleGroups(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	createRuleGroups(t, ctx, c)

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListFirewallRuleGroupsPaginator(c, &awsr53r.ListFirewallRuleGroupsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListFirewallRuleGroupsOutput) []string {
			ids := make([]string, 0, len(o.FirewallRuleGroups))
			for _, g := range o.FirewallRuleGroups {
				ids = append(ids, aws.ToString(g.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteFirewallRuleGroup(ctx, &awsr53r.DeleteFirewallRuleGroupInput{FirewallRuleGroupId: aws.String(first[0])})
		check(t, err, "DeleteFirewallRuleGroup")
	})
}

func pageFirewallRuleGroupAssociations(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	for i, rg := range createRuleGroups(t, ctx, c) {
		_, err := c.AssociateFirewallRuleGroup(ctx, &awsr53r.AssociateFirewallRuleGroupInput{
			CreatorRequestId:    aws.String(fmt.Sprintf("assoc-%d", i)),
			FirewallRuleGroupId: aws.String(rg),
			Name:                aws.String(fmt.Sprintf("assoc-%d", i)),
			Priority:            aws.Int32(int32(101 + i)), //nolint:gosec // a small loop index
			VpcId:               aws.String(fmt.Sprintf("vpc-%d", i)),
		})
		check(t, err, "AssociateFirewallRuleGroup")
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListFirewallRuleGroupAssociationsPaginator(c,
			&awsr53r.ListFirewallRuleGroupAssociationsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListFirewallRuleGroupAssociationsOutput) []string {
			ids := make([]string, 0, len(o.FirewallRuleGroupAssociations))
			for _, a := range o.FirewallRuleGroupAssociations {
				ids = append(ids, aws.ToString(a.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DisassociateFirewallRuleGroup(ctx, &awsr53r.DisassociateFirewallRuleGroupInput{
			FirewallRuleGroupAssociationId: aws.String(first[0]),
		})
		check(t, err, "DisassociateFirewallRuleGroup")
	})
}

// Firewall rules list by priority; the change deletes the first one.
func pageFirewallRules(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	group := createRuleGroups(t, ctx, c)[0]

	for i, dl := range createDomainLists(t, ctx, c) {
		_, err := c.CreateFirewallRule(ctx, &awsr53r.CreateFirewallRuleInput{
			CreatorRequestId:     aws.String(fmt.Sprintf("rule-%d", i)),
			FirewallRuleGroupId:  aws.String(group),
			FirewallDomainListId: aws.String(dl),
			Name:                 aws.String(fmt.Sprintf("rule-%d", i)),
			Priority:             aws.Int32(int32(500 - 10*i)), //nolint:gosec // a small loop index
			Action:               r53rtypes.ActionAllow,
		})
		check(t, err, "CreateFirewallRule")
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListFirewallRulesPaginator(c, &awsr53r.ListFirewallRulesInput{
			FirewallRuleGroupId: aws.String(group), MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListFirewallRulesOutput) []string {
			ids := make([]string, 0, len(o.FirewallRules))
			for _, r := range o.FirewallRules {
				ids = append(ids, aws.ToString(r.FirewallDomainListId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteFirewallRule(ctx, &awsr53r.DeleteFirewallRuleInput{
			FirewallRuleGroupId: aws.String(group), FirewallDomainListId: aws.String(first[0]),
		})
		check(t, err, "DeleteFirewallRule")
	})
}

func pageOutpostResolvers(t *testing.T, ctx context.Context, c *awsr53r.Client) {
	for i := range pagedItems {
		_, err := c.CreateOutpostResolver(ctx, &awsr53r.CreateOutpostResolverInput{
			CreatorRequestId:      aws.String(fmt.Sprintf("op-%d", i)),
			Name:                  aws.String(fmt.Sprintf("op-%d", i)),
			OutpostArn:            aws.String(fmt.Sprintf("arn:aws:outposts:us-east-1:123:outpost/op-%d", i)),
			PreferredInstanceType: aws.String("m5.large"),
			InstanceCount:         aws.Int32(4),
		})
		check(t, err, "CreateOutpostResolver")
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsr53r.NewListOutpostResolversPaginator(c, &awsr53r.ListOutpostResolversInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsr53r.ListOutpostResolversOutput) []string {
			ids := make([]string, 0, len(o.OutpostResolvers))
			for _, r := range o.OutpostResolvers {
				ids = append(ids, aws.ToString(r.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteOutpostResolver(ctx, &awsr53r.DeleteOutpostResolverInput{Id: aws.String(first[0])})
		check(t, err, "DeleteOutpostResolver")
	})
}
