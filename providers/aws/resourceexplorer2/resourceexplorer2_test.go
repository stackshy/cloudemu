package resourceexplorer2_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/resourceexplorer2"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	east = "us-east-1"
	west = "us-west-2"
	acct = "123456789012"
)

type inventory []resourcediscovery.Resource

func (i inventory) List(context.Context, resourcediscovery.Query) ([]resourcediscovery.Resource, error) {
	return i, nil
}

type failingInventory struct{}

var errInventory = errors.New("inventory down")

func (failingInventory) List(context.Context, resourcediscovery.Query) ([]resourcediscovery.Resource, error) {
	return nil, errInventory
}

func newRegion(reg *resourceexplorer2.Registry, region string, opts ...config.Option) *resourceexplorer2.Mock {
	opts = append([]config.Option{config.WithRegion(region), config.WithAccountID(acct)}, opts...)
	m := resourceexplorer2.New(config.NewOptions(opts...), reg)
	m.SetInventory(fixtures())

	return m
}

func fixtures() inventory {
	return inventory{
		{
			Service: "compute", Type: "Instance", ARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-1", Region: east,
			Tags: map[string]string{"Env": "Prod", "team": "core infra"},
		},
		{
			Service: "networking", Type: "SecurityGroup", ARN: "arn:aws:ec2:us-east-1:123456789012:security-group/sg-1", Region: east,
			Tags: map[string]string{"env": "dev"},
		},
		{Service: "storage", Type: "Bucket", ARN: "arn:aws:s3:::billing-data", Region: west},
		{
			Service: "queue", Type: "x", ARN: "arn:aws:sqs:us-west-2:123456789012:billing", Region: west,
			Tags: map[string]string{"aws:cloudformation:stack-name": "s", "awsApplication": "arn:aws:resource-groups:us-east-1:1:group/Shop/abc"},
		},
		{Service: "iam", Type: "Role", ARN: "arn:aws:iam::123456789012:role/admin", Region: east, Tags: map[string]string{"env": "prod"}},
		// The same global role as listed by a second live Region.
		{Service: "iam", Type: "Role", ARN: "arn:aws:iam::123456789012:role/admin", Region: west, Tags: map[string]string{"env": "prod"}},
	}
}

func assertException(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr *driver.APIError

	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, want, apiErr.Exception)
}

// short names each result by the last segment of its ARN.
func short(rs []driver.Resource) []string {
	names := map[string]string{
		"arn:aws:ec2:us-east-1:123456789012:instance/i-1":        "vm",
		"arn:aws:ec2:us-east-1:123456789012:security-group/sg-1": "sg",
		"arn:aws:s3:::billing-data":                              "bucket",
		"arn:aws:sqs:us-west-2:123456789012:billing":             "queue",
		"arn:aws:iam::123456789012:role/admin":                   "role",
	}

	out := make([]string, len(rs))
	for i := range rs {
		out[i] = names[rs[i].ARN]
	}

	return out
}

func TestSearchGrammar(t *testing.T) {
	m := newRegion(nil, east)

	all := []string{"vm", "sg", "bucket", "queue", "role"}

	for query, want := range map[string][]string{
		"":  all,
		"*": all,
		// Free text: whole words, joined with OR, over ARN, type and tags.
		"billing":                {"bucket", "queue"},
		"bill":                   {},
		"bill*":                  {"bucket", "queue"},
		"nosuchthing":            {},
		"billing admin":          {"bucket", "queue", "role"},
		"CORE":                   {"vm"},
		`"core infra"`:           {"vm"},
		`"infra core"`:           {},
		"billing-data":           {"bucket", "queue"},
		`"billing-data"`:         {"bucket"},
		`billing\-data`:          {"bucket"},
		"-billing":               {"vm", "sg", "role"},
		"billing service:s3":     {"bucket"},
		"billing -service:s3":    {"queue"},
		"cat:blue":               {},
		"region:us-west-2 admin": {},
		// Filters: AND between terms, OR between values, any case.
		"service:EC2":                          {"vm", "sg"},
		"service:ec2,s3":                       {"vm", "sg", "bucket"},
		"-service:ec2":                         {"bucket", "queue", "role"},
		"resourcetype:ec2:security-group":      {"sg"},
		"resourcetype:ec2:securitygroup":       {},
		"resourcetype:ec2:*":                   {"vm", "sg"},
		"region:us-east*":                      {"vm", "sg"},
		"region:global":                        {"role"},
		"region:us-east-1 region:us-west-2":    {},
		"region:us-east-1,us-west-2":           {"vm", "sg", "bucket", "queue"},
		"accountid:123456789012":               all,
		"accountid:1":                          {},
		"id:arn:aws:s3:::billing-data":         {"bucket"},
		"resourcetype.supports:tags":           all,
		"tag:env=prod":                         {"vm"},
		`-tag:"env=prod"`:                      {"sg", "bucket", "queue", "role"},
		`tag:team="core infra"`:                {"vm"},
		"tag:env=prod,env=dev":                 {"vm", "sg"},
		"tag:env=p*":                           {"vm"},
		"tag:all":                              {"vm", "sg", "queue"},
		"tag:none":                             {"bucket", "role"}, // awsApplication has no aws: prefix
		"tag.key:env":                          {"vm", "sg"},
		"tag.key:env -tag.value:dev":           {"vm"},
		"tag.value:prod":                       {"vm"},
		"application:shop":                     {"queue"},
		"tag.env:prod":                         {"vm"}, // CloudEmu extension
		"tag.env:":                             {"vm", "sg"},
		"service:ec2 tag.key:env -tag:env=dev": {"vm"},
	} {
		t.Run(query, func(t *testing.T) {
			out, err := m.Search(context.Background(), driver.SearchInput{Query: query})
			require.NoError(t, err)
			assert.ElementsMatch(t, want, short(out.Resources))
			assert.Equal(t, len(want), out.Total)
			assert.True(t, out.Complete)
		})
	}
}

func TestSearchRejectsBadQueries(t *testing.T) {
	m := newRegion(nil, east)

	for _, q := range []string{"tag:env", "tag:=x", "tag:", "tag.key:", "tag.value:a,", string(make([]byte, 1281))} {
		_, err := m.Search(context.Background(), driver.SearchInput{Query: q})
		assertException(t, err, driver.ExValidation)
	}

	for _, q := range []string{"service:", "region:us-east-1,"} {
		_, err := m.ListResources(context.Background(), driver.SearchInput{Query: q})
		assertException(t, err, driver.ExValidation)
	}

	_, err := m.ListResources(context.Background(), driver.SearchInput{Query: "freetext"})
	assertException(t, err, driver.ExValidation)
}

// TestSearchReadsMalformedFilterAsText checks that a filter without a usable
// value is free text when the view includes tags, and an error when it does not.
func TestSearchReadsMalformedFilterAsText(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	plain, err := m.CreateView(ctx, driver.CreateViewInput{Name: "plain"})
	require.NoError(t, err)
	tagged, err := m.CreateView(ctx, driver.CreateViewInput{Name: "tagged", IncludedProperties: []string{"tags"}})
	require.NoError(t, err)

	for _, q := range []string{"service:", "service:ec2,", "region:us-east-1,", "resourcetype.supports:cost", "application:"} {
		_, err := m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, Query: q})
		assertException(t, err, driver.ExValidation)

		out, err := m.Search(ctx, driver.SearchInput{ViewARN: tagged.ARN, Query: "billing-data " + q})
		require.NoError(t, err, q)
		assert.Contains(t, short(out.Resources), "bucket", "the rest of the query still applies")
	}

	out, err := m.Search(ctx, driver.SearchInput{ViewARN: tagged.ARN, Query: "service:"})
	require.NoError(t, err)
	assert.Empty(t, out.Resources)
}

func TestSearchRanksByKeywordsMatched(t *testing.T) {
	out, err := newRegion(nil, east).Search(context.Background(), driver.SearchInput{Query: "billing bucket"})
	require.NoError(t, err)
	assert.Equal(t, []string{"bucket", "queue"}, short(out.Resources))
}

func TestSearchResourceFields(t *testing.T) {
	m := newRegion(nil, east)

	out, err := m.Search(context.Background(), driver.SearchInput{Query: "resourcetype:ec2:instance"})
	require.NoError(t, err)
	require.Len(t, out.Resources, 1)

	got := out.Resources[0]
	assert.Equal(t, acct, got.OwningAccountID)
	assert.Equal(t, "ec2", got.Service)
	assert.False(t, got.LastReportedAt.IsZero())
	assert.Equal(t, "Prod", got.Tags["Env"])

	// Results do not alias the inventory.
	got.Tags["Env"] = "changed"

	again, err := m.Search(context.Background(), driver.SearchInput{Query: "tag:env=prod"})
	require.NoError(t, err)
	assert.Len(t, again.Resources, 1)
}

func TestSearchPropagatesInventoryErrors(t *testing.T) {
	_, err := newRegion(nil, east).WithInventory(failingInventory{}).Search(context.Background(), driver.SearchInput{})
	require.ErrorIs(t, err, errInventory)
}

func TestResourceTypes(t *testing.T) {
	const prefix = "arn:aws:x:us-east-1:123456789012:"

	for _, tc := range []struct{ service, typ, arn, want string }{
		{"networking", "NetworkInterface", "", "ec2:network-interface"},
		{"networking", "NatGateway", "", "ec2:natgateway"},
		{"networking", "PeeringConnection", "", "ec2:vpc-peering-connection"},
		{"networking", "ElasticIP", "", "ec2:elastic-ip"},
		{"logging", "LogGroup", "", "logs:log-group"},
		{"relationaldb", "DBInstance", "", "rds:db"},
		{"dns", "Zone", "", "route53:hostedzone"},
		{"loadbalancer", "LoadBalancer", prefix + "loadbalancer/app/web/1", "elasticloadbalancing:loadbalancer/app"},
		{"loadbalancer", "LoadBalancer", prefix + "loadbalancer/classic", "elasticloadbalancing:loadbalancer"},
		{"network-firewall", "rule-group", prefix + "stateless-rulegroup/a", "network-firewall:stateless-rulegroup"},
		{"network-firewall", "rule-group", prefix + "stateful-rulegroup/a", "network-firewall:stateful-rulegroup"},
		{"sagemaker", "NotebookInstance", "", "sagemaker:notebook-instance"},
		{"sagemaker", "MLCluster", "", "sagemaker:cluster"},
		{"states", "stateMachine", "", "states:stateMachine"},
	} {
		arn := tc.arn
		if arn == "" {
			arn = prefix + "thing"
		}

		m := newRegion(nil, east)
		m.SetInventory(inventory{{Service: tc.service, Type: tc.typ, ARN: arn, Region: east}})

		out, err := m.Search(context.Background(), driver.SearchInput{})
		require.NoError(t, err)
		require.Len(t, out.Resources, 1)
		assert.Equal(t, tc.want, out.Resources[0].ResourceType)
	}
}

func TestSearchUsesDefaultView(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	v, err := m.CreateView(ctx, driver.CreateViewInput{Name: "s3-only", FilterString: "service:s3"})
	require.NoError(t, err)
	require.NoError(t, m.AssociateDefaultView(ctx, v.ARN))

	out, err := m.Search(ctx, driver.SearchInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"bucket"}, short(out.Resources))
	assert.Equal(t, v.ARN, out.ViewARN)

	out, err = m.ListResources(ctx, driver.SearchInput{Query: "region:us*"})
	require.NoError(t, err)
	assert.Equal(t, []string{"bucket"}, short(out.Resources))
	assert.Equal(t, v.ARN, out.ViewARN)
}

func TestViewWithoutTagsHidesThem(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	plain, err := m.CreateView(ctx, driver.CreateViewInput{Name: "plain", FilterString: "tag.key:team"})
	require.NoError(t, err)

	out, err := m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN})
	require.NoError(t, err)
	require.Equal(t, []string{"vm"}, short(out.Resources), "the view's own filter still sees tags")
	assert.Empty(t, out.Resources[0].Tags)

	out, err = m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, Query: "infra"})
	require.NoError(t, err)
	assert.Empty(t, out.Resources, "free text must not reach hidden tags")

	for _, q := range []string{"tag:env=prod", "tag.key:env", "tag.env:prod", "tag.env:p*", "tag.env:", "-tag.env:prod"} {
		_, err = m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, Query: q})
		assertException(t, err, driver.ExValidation)
		_, err = m.ListResources(ctx, driver.SearchInput{ViewARN: plain.ARN, Query: q})
		assertException(t, err, driver.ExValidation)
	}

	props := []string{"tags"}
	_, err = m.UpdateView(ctx, driver.UpdateViewInput{ARN: plain.ARN, IncludedProperties: &props})
	require.NoError(t, err)

	out, err = m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, Query: "tag:env=prod"})
	require.NoError(t, err)
	require.Len(t, out.Resources, 1)
	assert.NotEmpty(t, out.Resources[0].Tags)
}

func TestSearchPagesAndCap(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	const n = 1003

	inv := make(inventory, n)
	for i := range inv {
		inv[i] = resourcediscovery.Resource{Service: "storage", Type: "Bucket", ARN: fmt.Sprintf("arn:aws:s3:::b%04d", i), Region: east}
	}

	m.SetInventory(inv)

	size := int32(400)
	seen := map[string]bool{}
	page := driver.Page{MaxResults: &size}

	for {
		out, err := m.Search(ctx, driver.SearchInput{Page: page})
		require.NoError(t, err)
		assert.Equal(t, 1000, out.Total)
		assert.False(t, out.Complete)

		for i := range out.Resources {
			seen[out.Resources[i].ARN] = true
		}

		if out.NextToken == "" {
			break
		}

		page.NextToken = out.NextToken
	}

	assert.Len(t, seen, 1000)

	// ListResources is not capped, and pages at 1,000 unless asked for exactly that many.
	out, err := m.ListResources(ctx, driver.SearchInput{})
	require.NoError(t, err)
	assert.NotEmpty(t, out.NextToken)

	full := int32(1000)
	out, err = m.ListResources(ctx, driver.SearchInput{Page: driver.Page{MaxResults: &full}})
	require.NoError(t, err)
	assert.Empty(t, out.NextToken)

	for _, bad := range []driver.Page{{MaxResults: new(int32)}, {NextToken: "!!"}} {
		_, err = m.Search(ctx, driver.SearchInput{Page: bad})
		assertException(t, err, driver.ExValidation)
	}
}

func TestCreateIndexConflicts(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	implicit, err := m.GetIndex(ctx)
	require.NoError(t, err)

	in := driver.CreateIndexInput{ClientToken: "tok", Tags: map[string]string{"a": "b"}}
	created, err := m.CreateIndex(ctx, in)
	require.NoError(t, err, "the first CreateIndex takes over the implicit index")
	assert.Equal(t, implicit.ARN, created.ARN)
	assert.Equal(t, driver.IndexStateCreating, created.State)

	_, err = m.CreateIndex(ctx, driver.CreateIndexInput{})
	assertException(t, err, driver.ExConflict)

	again, err := m.CreateIndex(ctx, in)
	require.NoError(t, err, "a retry with the same token is not a conflict")
	assert.Equal(t, created.ARN, again.ARN)

	in.Tags = map[string]string{"a": "other"}
	_, err = m.CreateIndex(ctx, in)
	assertException(t, err, driver.ExConflict)
}

func TestAggregatorPromotion(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e, w := newRegion(reg, east), newRegion(reg, west)

	eastIdx, err := e.CreateIndex(ctx, driver.CreateIndexInput{})
	require.NoError(t, err)
	westIdx, err := w.CreateIndex(ctx, driver.CreateIndexInput{})
	require.NoError(t, err)

	out, err := e.Search(ctx, driver.SearchInput{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"vm", "sg", "role"}, short(out.Resources), "a LOCAL index covers its Region and global resources")

	up, err := e.UpdateIndexType(ctx, eastIdx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)
	assert.Equal(t, driver.IndexStateUpdating, up.State)
	assert.Equal(t, driver.IndexTypeAggregator, up.Type)

	got, err := e.GetIndex(ctx)
	require.NoError(t, err)
	assert.Equal(t, driver.IndexStateActive, got.State)
	assert.Equal(t, []string{west}, got.ReplicatingFrom)

	got, err = w.GetIndex(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{east}, got.ReplicatingTo)

	out, err = e.Search(ctx, driver.SearchInput{})
	require.NoError(t, err)
	assert.Len(t, out.Resources, 5, "an AGGREGATOR index covers every Region")

	_, err = w.UpdateIndexType(ctx, westIdx.ARN, driver.IndexTypeAggregator)
	assertException(t, err, driver.ExConflict)

	_, err = w.UpdateIndexType(ctx, eastIdx.ARN, driver.IndexTypeLocal)
	assertException(t, err, driver.ExNotFound)

	_, err = e.UpdateIndexType(ctx, eastIdx.ARN, "GLOBAL")
	assertException(t, err, driver.ExValidation)

	list, _, err := w.ListIndexes(ctx, driver.ListIndexesInput{Type: driver.IndexTypeAggregator})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, east, list[0].Region)

	// A Region whose index is deleted drops out of the aggregator.
	_, err = w.DeleteIndex(ctx, westIdx.ARN)
	require.NoError(t, err)

	out, err = e.Search(ctx, driver.SearchInput{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"vm", "sg", "role"}, short(out.Resources))

	_, err = w.Search(ctx, driver.SearchInput{})
	assertException(t, err, driver.ExUnauthorized)

	// Demoting frees the slot.
	_, err = e.UpdateIndexType(ctx, eastIdx.ARN, driver.IndexTypeLocal)
	require.NoError(t, err)

	westIdx, err = w.CreateIndex(ctx, driver.CreateIndexInput{})
	require.NoError(t, err)
	_, err = w.UpdateIndexType(ctx, westIdx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)
}

func TestImplicitIndexSearchesEveryRegion(t *testing.T) {
	out, err := newRegion(nil, east).Search(context.Background(), driver.SearchInput{})
	require.NoError(t, err)
	assert.Len(t, out.Resources, 5)
}

func TestIndexSettles(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := newRegion(nil, east, config.WithClock(clock), config.WithAsyncSettle())

	idx, err := m.CreateIndex(ctx, driver.CreateIndexInput{})
	require.NoError(t, err)

	state := func() string {
		got, err := m.GetIndex(ctx)
		require.NoError(t, err)

		return got.State
	}

	assert.Equal(t, driver.IndexStateCreating, state())
	clock.Advance(time.Minute)
	assert.Equal(t, driver.IndexStateActive, state())

	_, err = m.UpdateIndexType(ctx, idx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)
	assert.Equal(t, driver.IndexStateUpdating, state())
	clock.Advance(time.Minute)
	assert.Equal(t, driver.IndexStateActive, state())

	task, err := m.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{Regions: []string{west}, ViewName: "v"})
	require.NoError(t, err)

	regions, _, err := m.GetResourceExplorerSetup(ctx, task, driver.Page{})
	require.NoError(t, err)
	assert.Equal(t, driver.StatusInProgress, regions[0].IndexStep.Status)
	clock.Advance(time.Minute)

	regions, _, err = m.GetResourceExplorerSetup(ctx, task, driver.Page{})
	require.NoError(t, err)
	assert.Equal(t, driver.StatusSucceeded, regions[0].IndexStep.Status)
}

func TestCreateView(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)
	token, scope, empty := "tok", "arn:aws:organizations::1:organization/o-1", ""

	in := driver.CreateViewInput{Name: "v", ClientToken: &token, Scope: &scope, FilterString: "service:ec2", IncludedProperties: []string{"tags"}}
	v, err := m.CreateView(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, scope, v.Scope)

	again, err := m.CreateView(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, v.ARN, again.ARN)

	changed := in
	changed.FilterString = "service:s3"
	_, err = m.CreateView(ctx, changed)
	assertException(t, err, driver.ExConflict)

	_, err = m.CreateView(ctx, driver.CreateViewInput{Name: "v"})
	assertException(t, err, driver.ExConflict)

	for name, bad := range map[string]driver.CreateViewInput{
		"name":      {Name: "a b"},
		"free text": {Name: "w", FilterString: "hello"},
		"property":  {Name: "w", IncludedProperties: []string{"cost"}},
		"token":     {Name: "w", ClientToken: &empty},
		"scope":     {Name: "w", Scope: &empty},
		"tags":      {Name: "w", Tags: map[string]string{"": "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateView(ctx, bad)
			assertException(t, err, driver.ExValidation)
		})
	}
}

func TestBatchGetView(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	v, err := m.CreateView(ctx, driver.CreateViewInput{Name: "v"})
	require.NoError(t, err)

	views, failed, err := m.BatchGetView(ctx, []string{v.ARN, "arn:ghost"})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Len(t, failed, 1)
	assert.Equal(t, "arn:ghost", failed[0].ViewARN)

	_, _, err = m.BatchGetView(ctx, nil)
	assertException(t, err, driver.ExValidation)
	_, _, err = m.BatchGetView(ctx, make([]string, 21))
	assertException(t, err, driver.ExValidation)
}

func TestSetup(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e := newRegion(reg, east)

	_, err := e.CreateIndex(ctx, driver.CreateIndexInput{})
	require.NoError(t, err)
	_, err = e.CreateView(ctx, driver.CreateViewInput{Name: "main"})
	require.NoError(t, err)

	task, err := e.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{
		Regions: []string{west, east, west}, AggregatorRegions: []string{west}, ViewName: "main",
	})
	require.NoError(t, err)

	regions, _, err := e.GetResourceExplorerSetup(ctx, task, driver.Page{})
	require.NoError(t, err)
	require.Len(t, regions, 2)

	assert.Equal(t, driver.StatusSkipped, regions[0].IndexStep.Status, "the index existed")
	assert.Equal(t, driver.StatusFailed, regions[0].ViewStep.Status)
	assert.Equal(t, driver.ExConflict, regions[0].ViewStep.ErrorCode)
	assert.Equal(t, driver.StatusSucceeded, regions[1].IndexStep.Status)
	assert.Equal(t, driver.IndexTypeAggregator, regions[1].Index.Type)
	assert.Equal(t, "main", regions[1].View.Name)

	// The other Region sees what the setup made, even if it starts afterwards.
	w := newRegion(reg, west)
	arns, _, err := w.ListViews(ctx, driver.Page{})
	require.NoError(t, err)
	assert.Equal(t, []string{regions[1].View.ARN}, arns)

	_, err = e.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{
		Regions: []string{east}, AggregatorRegions: []string{east}, ViewName: "x",
	})
	assertException(t, err, driver.ExConflict)

	del, err := e.DeleteResourceExplorerSetup(ctx, driver.DeleteSetupInput{AllRegions: true})
	require.NoError(t, err)

	regions, _, err = e.GetResourceExplorerSetup(ctx, del, driver.Page{})
	require.NoError(t, err)
	require.Len(t, regions, 2)
	assert.Equal(t, driver.StatusSucceeded, regions[0].IndexStep.Status)

	list, _, err := e.ListIndexes(ctx, driver.ListIndexesInput{})
	require.NoError(t, err)
	assert.Empty(t, list)

	del, err = e.DeleteResourceExplorerSetup(ctx, driver.DeleteSetupInput{Regions: []string{east}})
	require.NoError(t, err)
	regions, _, err = e.GetResourceExplorerSetup(ctx, del, driver.Page{})
	require.NoError(t, err)
	assert.Equal(t, driver.StatusSkipped, regions[0].IndexStep.Status)
}

func TestSetupValidation(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	for _, in := range []driver.CreateSetupInput{
		{ViewName: "v"},
		{Regions: []string{"nowhere"}, ViewName: "v"},
		{Regions: []string{east}, ViewName: "bad name"},
		{Regions: []string{east}, AggregatorRegions: []string{east, west}, ViewName: "v"},
		{Regions: []string{east}, AggregatorRegions: []string{west}, ViewName: "v"},
	} {
		_, err := m.CreateResourceExplorerSetup(ctx, in)
		assertException(t, err, driver.ExValidation)
	}

	for _, in := range []driver.DeleteSetupInput{{}, {AllRegions: true, Regions: []string{east}}, {Regions: []string{"x"}}} {
		_, err := m.DeleteResourceExplorerSetup(ctx, in)
		assertException(t, err, driver.ExValidation)
	}

	_, _, err := m.GetResourceExplorerSetup(ctx, "nope", driver.Page{})
	assertException(t, err, driver.ExValidation)
	_, _, err = m.GetResourceExplorerSetup(ctx, "00000000-0000-0000-0000-000000000000", driver.Page{})
	assertException(t, err, driver.ExNotFound)
}

func TestAccountAndServiceOperations(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	cfg, err := m.GetAccountLevelServiceConfiguration(ctx)
	require.NoError(t, err)
	assert.Equal(t, "DISABLED", cfg.AWSServiceAccessStatus)

	_, _, err = m.ListIndexesForMembers(ctx, []string{acct}, driver.Page{})
	assertException(t, err, driver.ExAccessDenied)
	_, _, err = m.ListIndexesForMembers(ctx, nil, driver.Page{})
	assertException(t, err, driver.ExValidation)

	idx, err := m.GetServiceIndex(ctx)
	require.NoError(t, err)

	list, _, err := m.ListServiceIndexes(ctx, []string{east}, driver.Page{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, idx.ARN, list[0].ARN)

	_, err = m.GetServiceView(ctx, "arn:x")
	assertException(t, err, driver.ExNotFound)
	_, err = m.GetManagedView(ctx, "arn:x")
	assertException(t, err, driver.ExNotFound)
	_, err = m.GetManagedView(ctx, "")
	assertException(t, err, driver.ExValidation)

	for _, list := range []func() ([]string, string, error){
		func() ([]string, string, error) { return m.ListServiceViews(ctx, driver.Page{}) },
		func() ([]string, string, error) { return m.ListManagedViews(ctx, nil, driver.Page{}) },
		func() ([]string, string, error) { return m.ListStreamingAccessForServices(ctx, driver.Page{}) },
	} {
		got, _, err := list()
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

func TestListSupportedResourceTypes(t *testing.T) {
	m := newRegion(nil, east)

	types, next, err := m.ListSupportedResourceTypes(context.Background(), driver.Page{})
	require.NoError(t, err)
	assert.Empty(t, next)
	assert.Contains(t, types, driver.SupportedResourceType{Service: "ec2", ResourceType: "ec2:security-group"})
	assert.Contains(t, types, driver.SupportedResourceType{Service: "rds", ResourceType: "rds:db"})
	assert.True(t, slices.IsSortedFunc(types, func(a, b driver.SupportedResourceType) int {
		if a.ResourceType < b.ResourceType {
			return -1
		}

		return 1
	}))
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e, w := newRegion(reg, east), newRegion(reg, west)

	_, err := e.CreateIndex(ctx, driver.CreateIndexInput{})
	require.NoError(t, err)

	idx, err := e.GetIndex(ctx)
	require.NoError(t, err)
	_, err = e.UpdateIndexType(ctx, idx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)

	v, err := w.CreateView(ctx, driver.CreateViewInput{Name: "v", FilterString: "service:s3", Tags: map[string]string{"a": "b"}})
	require.NoError(t, err)
	require.NoError(t, w.AssociateDefaultView(ctx, v.ARN))

	task, err := e.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{Regions: []string{"eu-west-1"}, ViewName: "eu"})
	require.NoError(t, err)

	westIdx, err := w.GetIndex(ctx)
	require.NoError(t, err)
	_, err = e.DeleteResourceExplorerSetup(ctx, driver.DeleteSetupInput{Regions: []string{"eu-west-1"}})
	require.NoError(t, err)

	data, err := e.Snapshot(ctx, true)
	require.NoError(t, err)

	reg2 := resourceexplorer2.NewRegistry()
	e2 := newRegion(reg2, east)
	late := newRegion(reg2, "ap-south-1")
	require.NoError(t, e2.Restore(ctx, data))

	got, err := e2.GetIndex(ctx)
	require.NoError(t, err)
	assert.Equal(t, idx.ARN, got.ARN)
	assert.Equal(t, driver.IndexTypeAggregator, got.Type)

	_, err = e2.CreateIndex(ctx, driver.CreateIndexInput{})
	assertException(t, err, driver.ExConflict)

	// Regions started after the restore pick up their restored state.
	w2 := newRegion(reg2, west)
	got, err = w2.GetIndex(ctx)
	require.NoError(t, err)
	assert.Equal(t, westIdx.ARN, got.ARN)

	def, err := w2.GetDefaultView(ctx)
	require.NoError(t, err)
	assert.Equal(t, v.ARN, def)

	view, err := w2.GetView(ctx, def)
	require.NoError(t, err)
	assert.Equal(t, v, view)

	_, _, err = e2.GetResourceExplorerSetup(ctx, task, driver.Page{})
	require.NoError(t, err)

	// A deleted index stays deleted; a Region the snapshot never saw has one.
	_, err = newRegion(reg2, "eu-west-1").GetIndex(ctx)
	assertException(t, err, driver.ExNotFound)
	_, err = late.GetIndex(ctx)
	require.NoError(t, err)

	require.Error(t, e2.Restore(ctx, []byte("{")))
}

func TestConcurrentUse(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e, w := newRegion(reg, east), newRegion(reg, west)

	v, err := e.CreateView(ctx, driver.CreateViewInput{Name: "v", Tags: map[string]string{"a": "b"}})
	require.NoError(t, err)
	require.NoError(t, e.AssociateDefaultView(ctx, v.ARN))

	done := make(chan int)

	const workers = 8
	for i := range workers {
		go func() {
			defer func() { done <- i }()

			for j := range 50 {
				_ = e.TagResource(ctx, v.ARN, map[string]string{"k": fmt.Sprint(j)})
				_, _ = w.CreateView(ctx, driver.CreateViewInput{Name: "same"})
				_, _ = e.GetView(ctx, v.ARN)
				_, _ = e.Search(ctx, driver.SearchInput{Query: "billing"})
				_, _, _ = w.ListIndexes(ctx, driver.ListIndexesInput{})
				_, _ = e.Snapshot(ctx, false)
				_ = e.UntagResource(ctx, v.ARN, []string{"k"})
			}
		}()
	}

	for range workers {
		<-done
	}

	arns, _, err := w.ListViews(ctx, driver.Page{})
	require.NoError(t, err)
	assert.Len(t, arns, 1, "concurrent creates of one name make one view")
}
