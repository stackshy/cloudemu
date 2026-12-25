package networkfirewall_test

import (
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/networkfirewall"
	nftypes "github.com/aws/aws-sdk-go-v2/service/networkfirewall/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const pagedItems = 5

// pageStack is a firewall on a fake clock, so a case can add a report or a
// flow operation that sorts before the ones already listed.
type pageStack struct {
	c     *networkfirewall.Client
	clock *config.FakeClock
	pol   string
	fw    string
}

func newPageStack(t *testing.T) *pageStack {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{NetworkFirewall: cloudemu.NewAWS(config.WithClock(clock)).NetworkFirewall}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(bg, awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	require.NoError(t, err)

	s := &pageStack{c: networkfirewall.NewFromConfig(cfg, func(o *networkfirewall.Options) { o.BaseEndpoint = aws.String(ts.URL) }), clock: clock}
	s.pol = s.policy(t, "pol-main")

	fw, err := s.c.CreateFirewall(bg, &networkfirewall.CreateFirewallInput{
		FirewallName: aws.String("fw-main"), FirewallPolicyArn: aws.String(s.pol), VpcId: aws.String("vpc-0aaa"),
		SubnetMappings: []nftypes.SubnetMapping{{SubnetId: aws.String("subnet-main")}},
	})
	require.NoError(t, err)

	s.fw = aws.ToString(fw.Firewall.FirewallArn)

	return s
}

func (s *pageStack) policy(t *testing.T, name string) string {
	t.Helper()

	out, err := s.c.CreateFirewallPolicy(bg, &networkfirewall.CreateFirewallPolicyInput{
		FirewallPolicyName: aws.String(name),
		FirewallPolicy: &nftypes.FirewallPolicy{
			StatelessDefaultActions: []string{"aws:forward_to_sfe"}, StatelessFragmentDefaultActions: []string{"aws:forward_to_sfe"},
		},
	})
	require.NoError(t, err)

	return aws.ToString(out.FirewallPolicyResponse.FirewallPolicyArn)
}

// TestListPaginators walks each Network Firewall list with the SDK paginator,
// two items a page, and changes the list after the first page.
func TestListPaginators(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, s *pageStack)
	}{
		{"ListFirewalls", pageFirewalls},
		{"ListFirewallPolicies", pagePolicies},
		{"ListRuleGroups", pageRuleGroups},
		{"ListTLSInspectionConfigurations", pageTLSConfigs},
		{"ListVpcEndpointAssociations", pageVpcEndpointAssociations},
		{"ListAnalysisReports", pageAnalysisReports},
		{"ListFlowOperations", pageFlowOperations},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.run(t, newPageStack(t)) })
	}
}

func pageFirewalls(t *testing.T, s *pageStack) {
	for i := range pagedItems {
		_, err := s.c.CreateFirewall(bg, &networkfirewall.CreateFirewallInput{
			FirewallName: aws.String(fmt.Sprintf("fw-%d", i)), FirewallPolicyArn: aws.String(s.pol), VpcId: aws.String(fmt.Sprintf("vpc-%x", 0xb0+i)),
		})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListFirewallsPaginator(s.c, &networkfirewall.ListFirewallsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListFirewallsOutput) []string {
			ids := make([]string, 0, len(o.Firewalls))
			for _, f := range o.Firewalls {
				ids = append(ids, aws.ToString(f.FirewallName))
			}

			return ids
		})
	}, func(first []string) {
		_, err := s.c.DeleteFirewall(bg, &networkfirewall.DeleteFirewallInput{FirewallName: aws.String(first[0])})
		require.NoError(t, err)
	})
}

func pagePolicies(t *testing.T, s *pageStack) {
	for i := range pagedItems {
		s.policy(t, fmt.Sprintf("pol-%d", i))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListFirewallPoliciesPaginator(s.c, &networkfirewall.ListFirewallPoliciesInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListFirewallPoliciesOutput) []string {
			ids := make([]string, 0, len(o.FirewallPolicies))
			for _, f := range o.FirewallPolicies {
				ids = append(ids, aws.ToString(f.Name))
			}

			return ids
		})
	}, func(first []string) {
		_, err := s.c.DeleteFirewallPolicy(bg, &networkfirewall.DeleteFirewallPolicyInput{FirewallPolicyName: aws.String(first[0])})
		require.NoError(t, err)
	})
}

func pageRuleGroups(t *testing.T, s *pageStack) {
	for i := range pagedItems {
		_, err := s.c.CreateRuleGroup(bg, &networkfirewall.CreateRuleGroupInput{
			RuleGroupName: aws.String(fmt.Sprintf("rg-%d", i)), Type: nftypes.RuleGroupTypeStateful, Capacity: aws.Int32(10),
			Rules: aws.String(fmt.Sprintf(`alert tcp any any -> any 80 (msg:"web"; sid:%d;)`, i+1)),
		})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListRuleGroupsPaginator(s.c, &networkfirewall.ListRuleGroupsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListRuleGroupsOutput) []string {
			ids := make([]string, 0, len(o.RuleGroups))
			for _, g := range o.RuleGroups {
				ids = append(ids, aws.ToString(g.Name))
			}

			return ids
		})
	}, func(first []string) {
		_, err := s.c.DeleteRuleGroup(bg, &networkfirewall.DeleteRuleGroupInput{RuleGroupName: aws.String(first[0]), Type: nftypes.RuleGroupTypeStateful})
		require.NoError(t, err)
	})
}

func pageTLSConfigs(t *testing.T, s *pageStack) {
	for i := range pagedItems {
		_, err := s.c.CreateTLSInspectionConfiguration(bg, &networkfirewall.CreateTLSInspectionConfigurationInput{
			TLSInspectionConfigurationName: aws.String(fmt.Sprintf("tls-%d", i)),
			TLSInspectionConfiguration:     tlsConfig("arn:aws:acm:us-east-1:123456789012:certificate/c1"),
		})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListTLSInspectionConfigurationsPaginator(s.c,
			&networkfirewall.ListTLSInspectionConfigurationsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListTLSInspectionConfigurationsOutput) []string {
			ids := make([]string, 0, len(o.TLSInspectionConfigurations))
			for _, c := range o.TLSInspectionConfigurations {
				ids = append(ids, aws.ToString(c.Name))
			}

			return ids
		})
	}, func(first []string) {
		_, err := s.c.DeleteTLSInspectionConfiguration(bg, &networkfirewall.DeleteTLSInspectionConfigurationInput{
			TLSInspectionConfigurationName: aws.String(first[0]),
		})
		require.NoError(t, err)
	})
}

func pageVpcEndpointAssociations(t *testing.T, s *pageStack) {
	for i := range pagedItems {
		_, err := s.c.CreateVpcEndpointAssociation(bg, &networkfirewall.CreateVpcEndpointAssociationInput{
			FirewallArn: aws.String(s.fw), VpcId: aws.String(fmt.Sprintf("vpc-%x", 0xb0+i)),
			SubnetMapping: &nftypes.SubnetMapping{SubnetId: aws.String(fmt.Sprintf("subnet-%d", i))},
		})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListVpcEndpointAssociationsPaginator(s.c, &networkfirewall.ListVpcEndpointAssociationsInput{
			FirewallArn: aws.String(s.fw), MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListVpcEndpointAssociationsOutput) []string {
			ids := make([]string, 0, len(o.VpcEndpointAssociations))
			for _, a := range o.VpcEndpointAssociations {
				ids = append(ids, aws.ToString(a.VpcEndpointAssociationArn))
			}

			return ids
		})
	}, func(first []string) {
		_, err := s.c.DeleteVpcEndpointAssociation(bg, &networkfirewall.DeleteVpcEndpointAssociationInput{
			VpcEndpointAssociationArn: aws.String(first[0]),
		})
		require.NoError(t, err)
	})
}

// Reports list oldest first and cannot be deleted, so the change starts one
// with the clock set back: it sorts before every listed report.
func pageAnalysisReports(t *testing.T, s *pageStack) {
	_, err := s.c.UpdateFirewallAnalysisSettings(bg, &networkfirewall.UpdateFirewallAnalysisSettingsInput{
		FirewallArn: aws.String(s.fw), EnabledAnalysisTypes: []nftypes.EnabledAnalysisType{nftypes.EnabledAnalysisTypeTlsSni},
	})
	require.NoError(t, err)

	start := func() {
		_, err := s.c.StartAnalysisReport(bg, &networkfirewall.StartAnalysisReportInput{
			FirewallArn: aws.String(s.fw), AnalysisType: nftypes.EnabledAnalysisTypeTlsSni,
		})
		require.NoError(t, err)
	}

	for range pagedItems {
		s.clock.Advance(time.Minute)
		start()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListAnalysisReportsPaginator(s.c, &networkfirewall.ListAnalysisReportsInput{
			FirewallArn: aws.String(s.fw), MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListAnalysisReportsOutput) []string {
			ids := make([]string, 0, len(o.AnalysisReports))
			for _, r := range o.AnalysisReports {
				ids = append(ids, aws.ToString(r.AnalysisReportId))
			}

			return ids
		})
	}, func([]string) {
		s.clock.Set(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
		start()
	})
}

func pageFlowOperations(t *testing.T, s *pageStack) {
	start := func() {
		_, err := s.c.StartFlowFlush(bg, &networkfirewall.StartFlowFlushInput{
			FirewallArn: aws.String(s.fw), AvailabilityZone: aws.String("us-east-1c"),
			FlowFilters: []nftypes.FlowFilter{{SourcePort: aws.String("80")}},
		})
		require.NoError(t, err)
	}

	for range pagedItems {
		s.clock.Advance(time.Minute)
		start()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := networkfirewall.NewListFlowOperationsPaginator(s.c, &networkfirewall.ListFlowOperationsInput{
			FirewallArn: aws.String(s.fw), AvailabilityZone: aws.String("us-east-1c"), MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(bg, p.HasMorePages, p.NextPage, func(o *networkfirewall.ListFlowOperationsOutput) []string {
			ids := make([]string, 0, len(o.FlowOperations))
			for _, op := range o.FlowOperations {
				ids = append(ids, aws.ToString(op.FlowOperationId))
			}

			return ids
		})
	}, func([]string) {
		s.clock.Set(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
		start()
	})
}
