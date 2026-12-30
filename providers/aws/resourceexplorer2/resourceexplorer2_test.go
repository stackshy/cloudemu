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
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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

	if reg == nil {
		reg = resourceexplorer2.NewRegistry()
	}

	m := resourceexplorer2.NewInRegistry(config.NewOptions(opts...), reg)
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

// exception is what the wire layer picks a Resource Explorer exception by.
type exception struct {
	code   cerrors.Code
	reason string
}

var (
	exAccessDenied = exception{code: cerrors.PermissionDenied, reason: driver.ReasonNotAdministrator}
	exConflict     = exception{code: cerrors.AlreadyExists}
	exNotFound     = exception{code: cerrors.NotFound}
	exUnauthorized = exception{code: cerrors.PermissionDenied, reason: driver.ReasonNoIndex}
	exValidation   = exception{code: cerrors.InvalidArgument}
	exARNLength    = exception{code: cerrors.InvalidArgument, reason: driver.ReasonARNLength}
)

func assertException(t *testing.T, err error, want exception) {
	t.Helper()

	require.Error(t, err)
	assert.Equal(t, want, exception{code: cerrors.GetCode(err), reason: cerrors.ReasonOf(err)}, "%v", err)
}

func ptr[T any](v T) *T { return &v }

// every is a search for everything.
func every() driver.SearchInput { return driver.SearchInput{QueryString: ptr("")} }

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
			out, err := m.Search(context.Background(), driver.SearchInput{QueryString: ptr(query)})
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
		_, err := m.Search(context.Background(), driver.SearchInput{QueryString: ptr(q)})
		assertException(t, err, exValidation)
	}

	for _, q := range []string{"service:", "region:us-east-1,"} {
		_, err := m.ListResources(context.Background(), driver.ListResourcesInput{FilterString: q})
		assertException(t, err, exValidation)
	}

	_, err := m.ListResources(context.Background(), driver.ListResourcesInput{FilterString: "freetext"})
	assertException(t, err, exValidation)
}

// TestSearchReadsMalformedFilterAsText checks that a filter without a usable
// value is free text when the view includes tags, and an error when it does not.
func TestSearchReadsMalformedFilterAsText(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	plain, err := m.CreateView(ctx, driver.ViewInput{Name: "plain"})
	require.NoError(t, err)
	tagged, err := m.CreateView(ctx, driver.ViewInput{Name: "tagged", Included: []string{"tags"}})
	require.NoError(t, err)

	for _, q := range []string{"service:", "service:ec2,", "region:us-east-1,", "resourcetype.supports:cost", "application:"} {
		_, err := m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, QueryString: ptr(q)})
		assertException(t, err, exValidation)

		out, err := m.Search(ctx, driver.SearchInput{ViewARN: tagged.ARN, QueryString: ptr("billing-data " + q)})
		require.NoError(t, err, q)
		assert.Contains(t, short(out.Resources), "bucket", "the rest of the query still applies")
	}

	// A query with a tag filter gets the error, in either order.
	for _, q := range []string{"tag.key:env service:", "service: tag.value:prod", "tag:all region:us-east-1,"} {
		_, err := m.Search(ctx, driver.SearchInput{ViewARN: tagged.ARN, QueryString: ptr(q)})
		assertException(t, err, exValidation)
	}

	out, err := m.Search(ctx, driver.SearchInput{ViewARN: tagged.ARN, QueryString: ptr("service:")})
	require.NoError(t, err)
	assert.Empty(t, out.Resources)
}

func TestSearchRanksByKeywordsMatched(t *testing.T) {
	out, err := newRegion(nil, east).Search(context.Background(), driver.SearchInput{QueryString: ptr("billing bucket")})
	require.NoError(t, err)
	assert.Equal(t, []string{"bucket", "queue"}, short(out.Resources))
}

func TestSearchResourceFields(t *testing.T) {
	m := newRegion(nil, east)

	out, err := m.Search(context.Background(), driver.SearchInput{QueryString: ptr("resourcetype:ec2:instance")})
	require.NoError(t, err)
	require.Len(t, out.Resources, 1)

	got := out.Resources[0]
	assert.Equal(t, acct, got.OwningAccountID)
	assert.Equal(t, "ec2", got.Service)
	assert.False(t, got.LastReportedAt.IsZero())
	assert.Equal(t, "Prod", got.Tags["Env"])

	// Results do not alias the inventory.
	got.Tags["Env"] = "changed"

	again, err := m.Search(context.Background(), driver.SearchInput{QueryString: ptr("tag:env=prod")})
	require.NoError(t, err)
	assert.Len(t, again.Resources, 1)
}

func TestSearchPropagatesInventoryErrors(t *testing.T) {
	m := newRegion(nil, east)
	m.SetInventory(failingInventory{})

	_, err := m.Search(context.Background(), every())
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

		out, err := m.Search(context.Background(), every())
		require.NoError(t, err)
		require.Len(t, out.Resources, 1)
		assert.Equal(t, tc.want, out.Resources[0].ResourceType)
	}
}

// TestAWSToPortableServicesRoundTrip checks that service:<awsname> finds the
// rows of the portable service the inventory files them under, and that they
// come back with that AWS name, so the filter and the answer stay symmetric.
func TestAWSToPortableServicesRoundTrip(t *testing.T) {
	for _, tc := range []struct{ aws, portable, typ string }{
		{"secretsmanager", resourcediscovery.ServiceSecrets, resourcediscovery.TypeSecret},
		{"ecr", resourcediscovery.ServiceContainer, resourcediscovery.TypeRepository},
		{"sqs", resourcediscovery.ServiceQueue, resourcediscovery.TypeQueue},
		{"sns", resourcediscovery.ServiceNotif, resourcediscovery.TypeTopic},
		{"route53", resourcediscovery.ServiceDNS, resourcediscovery.TypeZone},
		{"logs", resourcediscovery.ServiceLogging, resourcediscovery.TypeLogGroup},
		{"elasticache", resourcediscovery.ServiceCache, resourcediscovery.TypeCacheCluster},
		{"elasticloadbalancing", resourcediscovery.ServiceLB, resourcediscovery.TypeLoadBalancer},
		{"cloudwatch", resourcediscovery.ServiceMonitoring, resourcediscovery.TypeAlarm},
		{"s3", resourcediscovery.ServiceStorage, resourcediscovery.TypeBucket},
		{"dynamodb", resourcediscovery.ServiceDatabase, resourcediscovery.TypeTable},
		{"lambda", resourcediscovery.ServiceServerless, resourcediscovery.TypeFunction},
		{"rds", resourcediscovery.ServiceRelationalDB, resourcediscovery.TypeDBInstance},
		// ec2 holds both compute and networking.
		{"ec2", resourcediscovery.ServiceCompute, resourcediscovery.TypeInstance},
		{"ec2", resourcediscovery.ServiceNetworking, resourcediscovery.TypeVPC},
	} {
		t.Run(tc.aws+" "+tc.portable, func(t *testing.T) {
			m := newRegion(nil, east)
			m.SetInventory(inventory{
				{Service: tc.portable, Type: tc.typ, ARN: "arn:aws:x:us-east-1:123456789012:wanted", Region: east},
				{Service: "other", Type: "Thing", ARN: "arn:aws:x:us-east-1:123456789012:other", Region: east},
			})

			out, err := m.Search(context.Background(), driver.SearchInput{QueryString: ptr("service:" + tc.aws)})
			require.NoError(t, err)
			require.Len(t, out.Resources, 1)
			assert.Equal(t, "arn:aws:x:us-east-1:123456789012:wanted", out.Resources[0].ARN)
			assert.Equal(t, tc.aws, out.Resources[0].Service)
		})
	}
}

func TestSearchUsesDefaultView(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	v, err := m.CreateView(ctx, driver.ViewInput{Name: "s3-only", QueryString: "service:s3"})
	require.NoError(t, err)
	require.NoError(t, m.AssociateDefaultView(ctx, v.ARN))

	out, err := m.Search(ctx, every())
	require.NoError(t, err)
	assert.Equal(t, []string{"bucket"}, short(out.Resources))
	assert.Equal(t, v.ARN, out.ViewARN)

	out, err = m.ListResources(ctx, driver.ListResourcesInput{FilterString: "region:us*"})
	require.NoError(t, err)
	assert.Equal(t, []string{"bucket"}, short(out.Resources))
	assert.Equal(t, v.ARN, out.ViewARN)
}

func TestViewWithoutTagsHidesThem(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	plain, err := m.CreateView(ctx, driver.ViewInput{Name: "plain", QueryString: "tag.key:team"})
	require.NoError(t, err)

	out, err := m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, QueryString: ptr("")})
	require.NoError(t, err)
	require.Equal(t, []string{"vm"}, short(out.Resources), "the view's own filter still sees tags")
	assert.Empty(t, out.Resources[0].Tags)

	out, err = m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, QueryString: ptr("infra")})
	require.NoError(t, err)
	assert.Empty(t, out.Resources, "free text must not reach hidden tags")

	for _, q := range []string{"tag:env=prod", "tag.key:env", "tag.env:prod", "tag.env:p*", "tag.env:", "-tag.env:prod"} {
		_, err = m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, QueryString: ptr(q)})
		assertException(t, err, exValidation)
		_, err = m.ListResources(ctx, driver.ListResourcesInput{ViewARN: plain.ARN, FilterString: q})
		assertException(t, err, exValidation)
	}

	props := []string{"tags"}
	_, err = m.UpdateView(ctx, plain.ARN, driver.ViewUpdate{Included: &props})
	require.NoError(t, err)

	out, err = m.Search(ctx, driver.SearchInput{ViewARN: plain.ARN, QueryString: ptr("tag:env=prod")})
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
		out, err := m.Search(ctx, driver.SearchInput{Page: page, QueryString: ptr("")})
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
	out, err := m.ListResources(ctx, driver.ListResourcesInput{})
	require.NoError(t, err)
	assert.NotEmpty(t, out.NextToken)

	full := int32(1000)
	out, err = m.ListResources(ctx, driver.ListResourcesInput{Page: driver.Page{MaxResults: &full}})
	require.NoError(t, err)
	assert.Empty(t, out.NextToken)

	for _, bad := range []driver.Page{{MaxResults: new(int32)}, {NextToken: "!!"}} {
		_, err = m.Search(ctx, driver.SearchInput{Page: bad, QueryString: ptr("")})
		assertException(t, err, exValidation)
	}
}

func TestCreateIndexConflicts(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	implicit, err := m.GetIndex(ctx)
	require.NoError(t, err)

	in := driver.CreateIndexInput{ClientToken: "tok", Tags: map[string]string{"a": "b"}}
	created, err := m.CreateIndexWithOptions(ctx, in)
	require.NoError(t, err, "the first CreateIndex takes over the implicit index")
	assert.Equal(t, implicit.ARN, created.ARN)
	assert.Equal(t, driver.IndexStateCreating, created.State)

	_, err = m.CreateIndex(ctx, nil)
	assertException(t, err, exConflict)

	again, err := m.CreateIndexWithOptions(ctx, in)
	require.NoError(t, err, "a retry with the same token is not a conflict")
	assert.Equal(t, created.ARN, again.ARN)

	in.Tags = map[string]string{"a": "other"}
	_, err = m.CreateIndexWithOptions(ctx, in)
	assertException(t, err, exConflict)
}

func TestAggregatorPromotion(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e, w := newRegion(reg, east), newRegion(reg, west)

	eastIdx, err := e.CreateIndex(ctx, nil)
	require.NoError(t, err)
	westIdx, err := w.CreateIndex(ctx, nil)
	require.NoError(t, err)

	out, err := e.Search(ctx, every())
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

	out, err = e.Search(ctx, every())
	require.NoError(t, err)
	assert.Len(t, out.Resources, 5, "an AGGREGATOR index covers every Region")

	_, err = w.UpdateIndexType(ctx, westIdx.ARN, driver.IndexTypeAggregator)
	assertException(t, err, exConflict)

	_, err = w.UpdateIndexType(ctx, eastIdx.ARN, driver.IndexTypeLocal)
	assertException(t, err, exNotFound)

	_, err = e.UpdateIndexType(ctx, eastIdx.ARN, "GLOBAL")
	assertException(t, err, exValidation)

	list, _, err := w.ListIndexesPage(ctx, driver.ListIndexesInput{Type: driver.IndexTypeAggregator})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, east, list[0].Region)

	// A Region whose index is deleted drops out of the aggregator.
	_, _, err = w.DeleteIndex(ctx, westIdx.ARN)
	require.NoError(t, err)

	out, err = e.Search(ctx, every())
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"vm", "sg", "role"}, short(out.Resources))

	_, err = w.Search(ctx, every())
	assertException(t, err, exUnauthorized)

	// Demoting frees the slot.
	_, err = e.UpdateIndexType(ctx, eastIdx.ARN, driver.IndexTypeLocal)
	require.NoError(t, err)

	westIdx, err = w.CreateIndex(ctx, nil)
	require.NoError(t, err)
	_, err = w.UpdateIndexType(ctx, westIdx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)
}

func TestImplicitIndexSearchesEveryRegion(t *testing.T) {
	out, err := newRegion(nil, east).Search(context.Background(), every())
	require.NoError(t, err)
	assert.Len(t, out.Resources, 5)
}

func TestIndexSettles(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := newRegion(nil, east, config.WithClock(clock), config.WithAsyncSettle())

	idx, err := m.CreateIndex(ctx, nil)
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

	regions, _, err := m.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: task})
	require.NoError(t, err)
	assert.Equal(t, driver.StatusInProgress, regions[0].IndexStep.Status)
	clock.Advance(time.Minute)

	regions, _, err = m.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: task})
	require.NoError(t, err)
	assert.Equal(t, driver.StatusSucceeded, regions[0].IndexStep.Status)
}

func TestCreateView(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)
	token, scope, empty := "tok", "arn:aws:organizations::1:organization/o-1", ""

	in := driver.ViewInput{
		Name: "v", QueryString: "service:ec2", Included: []string{"tags"},
		Options: &driver.ViewOptions{ClientToken: &token, Scope: &scope},
	}
	v, err := m.CreateView(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, scope, v.Scope)

	again, err := m.CreateView(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, v.ARN, again.ARN)

	changed := in
	changed.QueryString = "service:s3"
	_, err = m.CreateView(ctx, changed)
	assertException(t, err, exConflict)

	_, err = m.CreateView(ctx, driver.ViewInput{Name: "v"})
	assertException(t, err, exConflict)

	for name, bad := range map[string]driver.ViewInput{
		"name":      {Name: "a b"},
		"free text": {Name: "w", QueryString: "hello"},
		"property":  {Name: "w", Included: []string{"cost"}},
		"token":     {Name: "w", Options: &driver.ViewOptions{ClientToken: &empty}},
		"scope":     {Name: "w", Options: &driver.ViewOptions{Scope: &empty}},
		"tags":      {Name: "w", Tags: map[string]string{"": "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateView(ctx, bad)
			assertException(t, err, exValidation)
		})
	}
}

func TestBatchGetView(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	v, err := m.CreateView(ctx, driver.ViewInput{Name: "v"})
	require.NoError(t, err)

	views, failed, err := m.BatchGetView(ctx, []string{v.ARN, "arn:ghost"})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Len(t, failed, 1)
	assert.Equal(t, "arn:ghost", failed[0].ViewARN)

	_, _, err = m.BatchGetView(ctx, nil)
	assertException(t, err, exValidation)
	_, _, err = m.BatchGetView(ctx, make([]string, 21))
	assertException(t, err, exValidation)
}

func TestSetup(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e := newRegion(reg, east)

	_, err := e.CreateIndex(ctx, nil)
	require.NoError(t, err)
	_, err = e.CreateView(ctx, driver.ViewInput{Name: "main"})
	require.NoError(t, err)

	task, err := e.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{
		Regions: []string{west, east, west}, AggregatorRegions: []string{west}, ViewName: "main",
	})
	require.NoError(t, err)

	regions, _, err := e.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: task})
	require.NoError(t, err)
	require.Len(t, regions, 2)

	assert.Equal(t, driver.StatusSkipped, regions[0].IndexStep.Status, "the index existed")
	assert.Equal(t, driver.StatusFailed, regions[0].ViewStep.Status)
	assert.Equal(t, driver.StepErrorConflict, regions[0].ViewStep.ErrorCode)
	assert.Equal(t, driver.StatusSucceeded, regions[1].IndexStep.Status)
	assert.Equal(t, driver.IndexTypeAggregator, regions[1].Index.Type)
	assert.Equal(t, "main", regions[1].View.Name)

	// The other Region sees what the setup made, even if it starts afterwards.
	w := newRegion(reg, west)
	arns, _, err := w.ListViewsPage(ctx, driver.Page{})
	require.NoError(t, err)
	assert.Equal(t, []string{regions[1].View.ARN}, arns)

	_, err = e.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{
		Regions: []string{east}, AggregatorRegions: []string{east}, ViewName: "x",
	})
	assertException(t, err, exConflict)

	del, err := e.DeleteResourceExplorerSetup(ctx, driver.DeleteSetupInput{AllRegions: true})
	require.NoError(t, err)

	regions, _, err = e.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: del})
	require.NoError(t, err)
	require.Len(t, regions, 2)
	assert.Equal(t, driver.StatusSucceeded, regions[0].IndexStep.Status)

	list, _, err := e.ListIndexesPage(ctx, driver.ListIndexesInput{})
	require.NoError(t, err)
	assert.Empty(t, list)

	del, err = e.DeleteResourceExplorerSetup(ctx, driver.DeleteSetupInput{Regions: []string{east}})
	require.NoError(t, err)
	regions, _, err = e.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: del})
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
		assertException(t, err, exValidation)
	}

	for _, in := range []driver.DeleteSetupInput{{}, {AllRegions: true, Regions: []string{east}}, {Regions: []string{"x"}}} {
		_, err := m.DeleteResourceExplorerSetup(ctx, in)
		assertException(t, err, exValidation)
	}

	_, _, err := m.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: "nope"})
	assertException(t, err, exValidation)
	_, _, err = m.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: "00000000-0000-0000-0000-000000000000"})
	assertException(t, err, exNotFound)
}

func TestAccountAndServiceOperations(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	cfg, err := m.GetAccountLevelServiceConfiguration(ctx)
	require.NoError(t, err)
	assert.Equal(t, "DISABLED", cfg.AWSServiceAccessStatus)

	_, _, err = m.ListIndexesForMembers(ctx, driver.ListMemberIndexesInput{AccountIDs: []string{acct}})
	assertException(t, err, exAccessDenied)
	_, _, err = m.ListIndexesForMembers(ctx, driver.ListMemberIndexesInput{})
	assertException(t, err, exValidation)

	idx, err := m.GetServiceIndex(ctx)
	require.NoError(t, err)

	list, _, err := m.ListServiceIndexes(ctx, driver.ListServiceIndexesInput{Regions: []string{east}})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, idx.ARN, list[0].ARN)

	_, err = m.GetServiceView(ctx, "arn:x")
	assertException(t, err, exNotFound)
	_, err = m.GetManagedView(ctx, "arn:x")
	assertException(t, err, exNotFound)
	_, err = m.GetManagedView(ctx, "")
	assertException(t, err, exARNLength)

	for _, list := range []func() ([]string, string, error){
		func() ([]string, string, error) { return m.ListServiceViews(ctx, driver.Page{}) },
		func() ([]string, string, error) { return m.ListManagedViews(ctx, driver.ListManagedViewsInput{}) },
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

	_, err := e.CreateIndex(ctx, nil)
	require.NoError(t, err)

	idx, err := e.GetIndex(ctx)
	require.NoError(t, err)
	_, err = e.UpdateIndexType(ctx, idx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)

	v, err := w.CreateView(ctx, driver.ViewInput{Name: "v", QueryString: "service:s3", Tags: map[string]string{"a": "b"}})
	require.NoError(t, err)
	require.NoError(t, w.AssociateDefaultView(ctx, v.ARN))

	task, err := e.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{Regions: []string{"eu-west-1"}, ViewName: "eu"})
	require.NoError(t, err)

	westIdx, err := w.GetIndex(ctx)
	require.NoError(t, err)
	_, err = e.DeleteResourceExplorerSetup(ctx, driver.DeleteSetupInput{Regions: []string{"eu-west-1"}})
	require.NoError(t, err)

	eastState, err := snapshottest.Take(ctx, e, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)
	westState, err := snapshottest.Take(ctx, w, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	reg2 := resourceexplorer2.NewRegistry()
	e2 := newRegion(reg2, east)
	late := newRegion(reg2, "ap-south-1")
	require.NoError(t, e2.Restore(ctx, eastState))

	got, err := e2.GetIndex(ctx)
	require.NoError(t, err)
	assert.Equal(t, idx.ARN, got.ARN)
	assert.Equal(t, driver.IndexTypeAggregator, got.Type)

	_, err = e2.CreateIndex(ctx, nil)
	assertException(t, err, exConflict)

	// A region without a mock gets one from its own state, as serve restores it.
	w2 := newRegion(reg2, west)
	require.NoError(t, w2.Restore(ctx, westState))
	got, err = w2.GetIndex(ctx)
	require.NoError(t, err)
	assert.Equal(t, westIdx.ARN, got.ARN)

	def, err := w2.GetDefaultView(ctx)
	require.NoError(t, err)
	assert.Equal(t, v.ARN, def)

	view, err := w2.GetView(ctx, def)
	require.NoError(t, err)
	assert.Equal(t, v, view)

	_, _, err = e2.GetResourceExplorerSetup(ctx, driver.GetSetupInput{TaskID: task})
	require.NoError(t, err)

	// A deleted index stays deleted; a Region the snapshot never saw has one.
	_, err = newRegion(reg2, "eu-west-1").GetIndex(ctx)
	assertException(t, err, exNotFound)
	_, err = late.GetIndex(ctx)
	require.NoError(t, err)

	require.Error(t, e2.Restore(ctx, snapshot.Segment{State: []byte("{")}))
}

// TestPlainListsHoldEveryPage compares the lists without pages with those that
// have them.
func TestPlainListsHoldEveryPage(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e := newRegion(reg, east)
	newRegion(reg, west)

	for i := range 51 {
		_, err := e.CreateView(ctx, driver.ViewInput{Name: fmt.Sprintf("v-%02d", i)})
		require.NoError(t, err)
	}

	arns, err := e.ListViews(ctx)
	require.NoError(t, err)
	assert.Len(t, arns, 51)

	page, next, err := e.ListViewsPage(ctx, driver.Page{})
	require.NoError(t, err)
	assert.Equal(t, arns[:50], page)

	page, next, err = e.ListViewsPage(ctx, driver.Page{NextToken: next})
	require.NoError(t, err)
	assert.Equal(t, arns[50:], page)
	assert.Empty(t, next)

	all, err := e.ListIndexes(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, []string{east, west}, []string{all[0].Region, all[1].Region})

	one, _, err := e.ListIndexesPage(ctx, driver.ListIndexesInput{Regions: []string{west}})
	require.NoError(t, err)
	assert.Equal(t, all[1:], one)
}

// TestPagesKeepTheirPlace deletes what each page lists before it asks for the
// next one, as a cleanup script does.
func TestPagesKeepTheirPlace(t *testing.T) {
	ctx := context.Background()
	two := int32(2)

	t.Run("views", func(t *testing.T) {
		m := newRegion(nil, east)

		for i := range 60 {
			_, err := m.CreateView(ctx, driver.ViewInput{Name: fmt.Sprintf("v-%02d", i)})
			require.NoError(t, err)
		}

		page, next, err := m.ListViewsPage(ctx, driver.Page{})
		require.NoError(t, err)

		for _, arn := range page {
			require.NoError(t, m.DeleteView(ctx, arn))
		}

		page, next, err = m.ListViewsPage(ctx, driver.Page{NextToken: next})
		require.NoError(t, err)
		assert.Len(t, page, 10)
		assert.Empty(t, next)
	})

	t.Run("indexes", func(t *testing.T) {
		reg := resourceexplorer2.NewRegistry()
		regions := map[string]*resourceexplorer2.Mock{}

		for _, name := range []string{"eu-west-1", east, west} {
			regions[name] = newRegion(reg, name)
		}

		page := driver.Page{MaxResults: &two}
		first, next, err := regions[east].ListIndexesPage(ctx, driver.ListIndexesInput{Page: page})
		require.NoError(t, err)
		require.Len(t, first, 2)

		_, _, err = regions[first[0].Region].DeleteIndex(ctx, first[0].ARN)
		require.NoError(t, err)

		page.NextToken = next
		rest, _, err := regions[east].ListIndexesPage(ctx, driver.ListIndexesInput{Page: page})
		require.NoError(t, err)
		require.Len(t, rest, 1)
		assert.Equal(t, west, rest[0].Region)
	})

	// The keyword matches the buckets with a tag twice, so they rank first.
	buckets := func() inventory {
		var inv inventory

		for i := range 6 {
			row := resourcediscovery.Resource{Service: "storage", Type: "Bucket", ARN: fmt.Sprintf("arn:aws:s3:::logs-%d", i), Region: east}
			if i%2 == 1 {
				row.Tags = map[string]string{"kind": "extra"}
			}

			inv = append(inv, row)
		}

		return inv
	}

	lists := map[string]func(m *resourceexplorer2.Mock, page driver.Page) (*driver.SearchOutput, error){
		"search": func(m *resourceexplorer2.Mock, page driver.Page) (*driver.SearchOutput, error) {
			return m.Search(ctx, driver.SearchInput{Page: page, QueryString: ptr("logs extra")})
		},
		"resources": func(m *resourceexplorer2.Mock, page driver.Page) (*driver.SearchOutput, error) {
			return m.ListResources(ctx, driver.ListResourcesInput{Page: page})
		},
	}
	for name, list := range lists {
		t.Run(name, func(t *testing.T) {
			m, left := newRegion(nil, east), buckets()
			page := driver.Page{MaxResults: &two}

			for range 3 {
				m.SetInventory(left)

				out, err := list(m, page)
				require.NoError(t, err)
				require.Len(t, out.Resources, 2)

				for i := range out.Resources {
					left = slices.DeleteFunc(slices.Clone(left), func(r resourcediscovery.Resource) bool { return r.ARN == out.Resources[i].ARN })
				}

				page.NextToken = out.NextToken
				assert.Equal(t, len(left) > 0, page.NextToken != "", "a token exactly while buckets are left")
			}

			assert.Empty(t, left)
		})
	}
}

// TestUndatedResourcesCarryTheSearchTime checks that a resource without a
// creation time is not reported before it can have existed.
func TestUndatedResourcesCarryTheSearchTime(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := newRegion(nil, east, config.WithClock(clock))
	clock.Advance(time.Hour)

	out, err := m.Search(context.Background(), driver.SearchInput{QueryString: ptr("service:s3")})
	require.NoError(t, err)
	require.Len(t, out.Resources, 1)
	assert.Equal(t, clock.Now().UTC(), out.Resources[0].LastReportedAt)
}

// TestRestoreReplacesSetUpRegions checks that a region a setup task reached, and
// that has no mock of its own, comes back with the region that ran the task and
// goes away when that one is restored to something else.
func TestRestoreReplacesSetUpRegions(t *testing.T) {
	ctx := context.Background()
	m := newRegion(nil, east)

	empty, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	_, err = m.CreateResourceExplorerSetup(ctx, driver.CreateSetupInput{
		Regions: []string{west}, AggregatorRegions: []string{west}, ViewName: "main",
	})
	require.NoError(t, err)

	want, err := m.ListIndexes(ctx)
	require.NoError(t, err)
	require.Len(t, want, 2)

	full, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	reg := resourceexplorer2.NewRegistry()
	r := newRegion(reg, east)
	require.NoError(t, r.Restore(ctx, full))

	got, err := r.ListIndexes(ctx)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	require.NoError(t, r.Restore(ctx, empty))
	got, err = r.ListIndexes(ctx)
	require.NoError(t, err)
	assert.Len(t, got, 1)

	require.NoError(t, r.Restore(ctx, full))
	arns, err := newRegion(reg, west).ListViews(ctx)
	require.NoError(t, err)
	assert.Len(t, arns, 1, "a region that starts later finds its views")
}

func TestConcurrentUse(t *testing.T) {
	ctx := context.Background()
	reg := resourceexplorer2.NewRegistry()
	e, w := newRegion(reg, east), newRegion(reg, west)

	v, err := e.CreateView(ctx, driver.ViewInput{Name: "v", Tags: map[string]string{"a": "b"}})
	require.NoError(t, err)
	require.NoError(t, e.AssociateDefaultView(ctx, v.ARN))

	done := make(chan int)

	const workers = 8
	for i := range workers {
		go func() {
			defer func() { done <- i }()

			for j := range 50 {
				_ = e.TagResource(ctx, v.ARN, map[string]string{"k": fmt.Sprint(j)})
				_, _ = w.CreateView(ctx, driver.ViewInput{Name: "same"})
				_, _ = e.GetView(ctx, v.ARN)
				_, _ = e.Search(ctx, driver.SearchInput{QueryString: ptr("billing")})
				_, _, _ = w.ListIndexesPage(ctx, driver.ListIndexesInput{})
				_, _ = snapshottest.Take(ctx, e, snapshot.Options{})
				_ = e.UntagResource(ctx, v.ARN, []string{"k"})
			}
		}()
	}

	for range workers {
		<-done
	}

	arns, _, err := w.ListViewsPage(ctx, driver.Page{})
	require.NoError(t, err)
	assert.Len(t, arns, 1, "concurrent creates of one name make one view")
}
