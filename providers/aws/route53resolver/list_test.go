package route53resolver

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

func mr(n int) *int32 { v := int32(n); return &v }

func seedEndpoints(t *testing.T, m *Mock, inbound, outbound int) {
	t.Helper()

	mk := func(dir string, n int) {
		for i := 0; i < n; i++ {
			_, err := m.CreateResolverEndpoint(context.Background(), &driver.CreateResolverEndpointInput{
				Name: fmt.Sprintf("%s-%d", dir, i), Direction: dir,
				SecurityGroupIDs: []string{"sg-1"},
				IPAddresses:      []driver.IPAddress{{SubnetID: "subnet-1"}, {SubnetID: "subnet-2"}},
			})
			require.NoError(t, err)
		}
	}

	mk("INBOUND", inbound)
	mk("OUTBOUND", outbound)
}

func TestListFiltersAndPagingCombined(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	seedEndpoints(t, m, 5, 3)

	filter := []driver.Filter{{Name: "Direction", Values: []string{"INBOUND"}}}

	all, next, err := m.ListResolverEndpoints(ctx, driver.ListOptions{Filters: filter})
	require.NoError(t, err)
	assert.Len(t, all, 5)
	assert.Empty(t, next)

	var got []string

	opts := driver.ListOptions{Filters: filter, MaxResults: mr(2)}

	for pages := 0; pages < 10; pages++ {
		page, tok, perr := m.ListResolverEndpoints(ctx, opts)
		require.NoError(t, perr)
		assert.LessOrEqual(t, len(page), 2)

		for _, e := range page {
			assert.Equal(t, "INBOUND", e.Direction)
			got = append(got, e.ID)
		}

		if tok == "" {
			break
		}

		opts.NextToken = tok
	}

	assert.Len(t, got, 5)
}

func TestListFilterVariantsAndErrors(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	seedEndpoints(t, m, 2, 1)

	// Legacy UPPER_SNAKE spelling and OR across values.
	got, _, err := m.ListResolverEndpoints(ctx, driver.ListOptions{
		Filters: []driver.Filter{{Name: "DIRECTION", Values: []string{"OUTBOUND", "NOPE"}}},
	})
	require.NoError(t, err)
	assert.Len(t, got, 1)

	// ANDed filters that exclude everything.
	got, _, err = m.ListResolverEndpoints(ctx, driver.ListOptions{Filters: []driver.Filter{
		{Name: "Direction", Values: []string{"INBOUND"}}, {Name: "Name", Values: []string{"OUTBOUND-0"}},
	}})
	require.NoError(t, err)
	assert.Empty(t, got)

	_, _, err = m.ListResolverEndpoints(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "Bogus", Values: []string{"x"}}}})
	assert.True(t, cerrors.IsInvalidArgument(err))

	for _, n := range []int{0, 101, -1} {
		_, _, err = m.ListResolverEndpoints(ctx, driver.ListOptions{MaxResults: mr(n)})
		assert.True(t, cerrors.IsInvalidArgument(err), "MaxResults %d", n)
	}

	_, _, err = m.ListResolverEndpoints(ctx, driver.ListOptions{NextToken: "not-a-token"})
	var typed *driver.TypedError
	require.ErrorAs(t, err, &typed)
	assert.Equal(t, driver.ExceptionInvalidNextToken, typed.Exception)
}

func TestListMaxResultsBoundsPerOperation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	// ListResolverConfigs: 5..100; ListFirewallConfigs: 5..10; ListFirewallDomains: 1..5000.
	_, _, err := m.ListResolverConfigs(ctx, driver.ListOptions{MaxResults: mr(4)})
	assert.True(t, cerrors.IsInvalidArgument(err))
	_, _, err = m.ListResolverConfigs(ctx, driver.ListOptions{MaxResults: mr(5)})
	assert.NoError(t, err)

	_, _, err = m.ListFirewallConfigs(ctx, driver.ListOptions{MaxResults: mr(11)})
	assert.True(t, cerrors.IsInvalidArgument(err))

	dl, err := m.CreateFirewallDomainList(ctx, "", "dl", nil)
	require.NoError(t, err)
	_, _, err = m.ListFirewallDomains(ctx, dl.ID, driver.ListOptions{MaxResults: mr(5000)})
	assert.NoError(t, err)
	_, _, err = m.ListFirewallDomains(ctx, dl.ID, driver.ListOptions{MaxResults: mr(5001)})
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestListRuleAndQueryLogFilters(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, dom := range []string{"a.example.com", "b.example.com"} {
		_, err := m.CreateResolverRule(ctx, &driver.CreateResolverRuleInput{
			Name: dom, RuleType: "FORWARD", DomainName: dom, TargetIPs: []driver.TargetAddress{{IP: "10.0.0.1"}},
		})
		require.NoError(t, err)
	}

	rules, _, err := m.ListResolverRules(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "DomainName", Values: []string{"a.example.com"}}}})
	require.NoError(t, err)
	assert.Len(t, rules, 1)

	rules, _, err = m.ListResolverRules(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "TargetIp", Values: []string{"10.0.0.1"}}}})
	require.NoError(t, err)
	assert.Len(t, rules, 2)

	_, err = m.CreateResolverQueryLogConfig(ctx, &driver.CreateQueryLogConfigInput{
		Name: "q", DestinationARN: "arn:aws:s3:::bucket",
	})
	require.NoError(t, err)

	qlcs, _, err := m.ListResolverQueryLogConfigs(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "Destination", Values: []string{"S3"}}}})
	require.NoError(t, err)
	assert.Len(t, qlcs, 1)

	qlcs, _, err = m.ListResolverQueryLogConfigs(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "Destination", Values: []string{"CloudWatchLogs"}}}})
	require.NoError(t, err)
	assert.Empty(t, qlcs)
}

func TestMutationProtectionOnAssociation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	rg, err := m.CreateFirewallRuleGroup(ctx, "", "rg", nil)
	require.NoError(t, err)

	a, err := m.AssociateFirewallRuleGroup(ctx, &driver.AssociateFirewallRuleGroupInput{
		FirewallRuleGroupID: rg.ID, Name: "a", Priority: 101, VPCID: "vpc-1", MutationProtection: "ENABLED",
	})
	require.NoError(t, err)

	_, err = m.DisassociateFirewallRuleGroup(ctx, a.ID)
	require.Error(t, err)

	_, err = m.UpdateFirewallRuleGroupAssociation(ctx, &driver.UpdateFirewallRuleGroupAssociationInput{ID: a.ID, Priority: ptr(int32(300))})
	require.Error(t, err)

	_, err = m.UpdateFirewallRuleGroupAssociation(ctx, &driver.UpdateFirewallRuleGroupAssociationInput{ID: a.ID, Name: ptr("renamed")})
	require.Error(t, err)

	// Re-sending the current values (what Terraform does) is not a change.
	_, err = m.UpdateFirewallRuleGroupAssociation(ctx, &driver.UpdateFirewallRuleGroupAssociationInput{
		ID: a.ID, Name: ptr("a"), Priority: ptr(int32(101)), MutationProtection: ptr("ENABLED"),
	})
	require.NoError(t, err)

	// Disabling together with other changes is allowed.
	_, err = m.UpdateFirewallRuleGroupAssociation(ctx, &driver.UpdateFirewallRuleGroupAssociationInput{
		ID: a.ID, Priority: ptr(int32(300)), MutationProtection: ptr("DISABLED"),
	})
	require.NoError(t, err)

	_, err = m.DisassociateFirewallRuleGroup(ctx, a.ID)
	require.NoError(t, err)
}

func TestListFirewallRuleTypesCatalogAndFilter(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	all, _, err := m.ListFirewallRuleTypes(ctx, driver.ListOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, all)

	only, _, err := m.ListFirewallRuleTypes(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "RuleType", Values: []string{"FirewallAdvancedThreatCategory"}}}})
	require.NoError(t, err)
	require.NotEmpty(t, only)

	for _, ty := range only {
		assert.Equal(t, "FirewallAdvancedThreatCategory", ty.RuleType)
	}

	_, _, err = m.ListFirewallRuleTypes(ctx, driver.ListOptions{Filters: []driver.Filter{{Name: "RuleType", Values: []string{"Nope"}}}})
	assert.True(t, cerrors.IsInvalidArgument(err))
}
