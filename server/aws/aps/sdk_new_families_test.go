package aps_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	awsamp "github.com/aws/aws-sdk-go-v2/service/amp"
	amptypes "github.com/aws/aws-sdk-go-v2/service/amp/types"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/aps"
	apssrv "github.com/stackshy/cloudemu/v2/server/aws/aps"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

const (
	testLogGroup = "arn:aws:logs:us-east-1:123456789012:log-group:/aps/q:*"
	testPolicy   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"123456789012"},"Action":"aps:QueryMetrics","Resource":"*"}]}`
	testScrape   = "scrape_configs:\n  - job_name: opensearch-exporter\n"
)

func must(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// statusOf returns the HTTP status behind an SDK result.
func statusOf(t *testing.T, md middleware.Metadata) int {
	t.Helper()

	resp, ok := awsmiddleware.GetRawResponse(md).(*smithyhttp.Response)
	if !ok {
		t.Fatal("no raw response")
	}

	return resp.StatusCode
}

func wantStatus(t *testing.T, op string, md middleware.Metadata, want int) {
	t.Helper()

	if got := statusOf(t, md); got != want {
		t.Errorf("%s status = %d, want %d", op, got, want)
	}
}

// wantCode checks the exception name and HTTP status of an SDK error.
func wantCode(t *testing.T, err error, code string, status int) {
	t.Helper()

	var (
		apiErr  smithy.APIError
		respErr *smithyhttp.ResponseError
	)

	if !errors.As(err, &apiErr) || !errors.As(err, &respErr) {
		t.Fatalf("got %v, want %s", err, code)
	}

	if apiErr.ErrorCode() != code || respErr.HTTPStatusCode() != status {
		t.Fatalf("got %s (%d), want %s (%d): %v", apiErr.ErrorCode(), respErr.HTTPStatusCode(), code, status, err)
	}
}

func newWorkspace(t *testing.T, c *awsamp.Client) *awsamp.CreateWorkspaceOutput {
	t.Helper()

	ws, err := c.CreateWorkspace(context.Background(), &awsamp.CreateWorkspaceInput{Alias: aws.String("w")})
	must(t, err)

	return ws
}

func TestSDKStatusCodes(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	ws := newWorkspace(t, c)
	wantStatus(t, "CreateWorkspace", ws.ResultMetadata, http.StatusAccepted)

	alias, err := c.UpdateWorkspaceAlias(ctx, &awsamp.UpdateWorkspaceAliasInput{WorkspaceId: ws.WorkspaceId, Alias: aws.String("x")})
	must(t, err)
	wantStatus(t, "UpdateWorkspaceAlias", alias.ResultMetadata, http.StatusNoContent)

	rules := []byte("groups:\n  - name: g\n")
	create, err := c.CreateRuleGroupsNamespace(ctx, &awsamp.CreateRuleGroupsNamespaceInput{
		WorkspaceId: ws.WorkspaceId, Name: aws.String("ns"), Data: rules,
	})
	must(t, err)
	wantStatus(t, "CreateRuleGroupsNamespace", create.ResultMetadata, http.StatusAccepted)

	put, err := c.PutRuleGroupsNamespace(ctx, &awsamp.PutRuleGroupsNamespaceInput{
		WorkspaceId: ws.WorkspaceId, Name: aws.String("ns"), Data: rules,
	})
	must(t, err)
	wantStatus(t, "PutRuleGroupsNamespace", put.ResultMetadata, http.StatusAccepted)

	arn := strings.Replace(aws.ToString(ws.Arn), ":workspace/", ":rulegroupsnamespace/", 1) + "/ns"
	for op, got := range map[string]struct {
		name, arn *string
		status    *amptypes.RuleGroupsNamespaceStatus
	}{"create": {create.Name, create.Arn, create.Status}, "put": {put.Name, put.Arn, put.Status}} {
		if aws.ToString(got.name) != "ns" || aws.ToString(got.arn) != arn ||
			got.status.StatusCode != amptypes.RuleGroupsNamespaceStatusCodeActive {
			t.Errorf("%s: name %s, arn %s, status %+v", op, aws.ToString(got.name), aws.ToString(got.arn), got.status)
		}
	}

	logging, err := c.CreateLoggingConfiguration(ctx, &awsamp.CreateLoggingConfigurationInput{
		WorkspaceId: ws.WorkspaceId, LogGroupArn: aws.String(testLogGroup),
	})
	must(t, err)
	wantStatus(t, "CreateLoggingConfiguration", logging.ResultMetadata, http.StatusAccepted)

	del, err := c.DeleteWorkspace(ctx, &awsamp.DeleteWorkspaceInput{WorkspaceId: ws.WorkspaceId})
	must(t, err)
	wantStatus(t, "DeleteWorkspace", del.ResultMetadata, http.StatusAccepted)
}

func TestSDKDefinitionErrors(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	ws := newWorkspace(t, c)

	_, err := c.CreateRuleGroupsNamespace(ctx, &awsamp.CreateRuleGroupsNamespaceInput{
		WorkspaceId: ws.WorkspaceId, Name: aws.String("ns"), Data: []byte("groupz: []"),
	})
	wantCode(t, err, driver.ExValidation, http.StatusBadRequest)

	var invalid *amptypes.ValidationException
	if !errors.As(err, &invalid) || invalid.Reason != amptypes.ValidationExceptionReasonFieldValidationFailed ||
		len(invalid.FieldList) != 1 || aws.ToString(invalid.FieldList[0].Name) != "data" {
		t.Fatalf("validation exception = %+v", invalid)
	}

	_, err = c.PutAlertManagerDefinition(ctx, &awsamp.PutAlertManagerDefinitionInput{
		WorkspaceId: ws.WorkspaceId, Data: []byte("alertmanager_config: |\n  route: {receiver: x}\n"),
	})
	wantCode(t, err, driver.ExValidation, http.StatusBadRequest)

	_, err = c.PutRuleGroupsNamespace(ctx, &awsamp.PutRuleGroupsNamespaceInput{
		WorkspaceId: ws.WorkspaceId, Name: aws.String("ns"), Data: []byte("groups: [{name: g, interval: 1s}]"),
	})
	wantCode(t, err, driver.ExServiceQuotaExceeded, http.StatusPaymentRequired)

	var quota *amptypes.ServiceQuotaExceededException
	if !errors.As(err, &quota) || aws.ToString(quota.ServiceCode) != "aps" || aws.ToString(quota.QuotaCode) != "L-8DEDEE8E" {
		t.Fatalf("quota exception = %+v", quota)
	}

	for _, alias := range []string{"", strings.Repeat("a", 101)} {
		_, err = c.CreateWorkspace(ctx, &awsamp.CreateWorkspaceInput{Alias: aws.String(alias)})
		wantCode(t, err, driver.ExValidation, http.StatusBadRequest)
	}

	for _, size := range []int32{0, -1, 1001} {
		_, err = c.ListWorkspaces(ctx, &awsamp.ListWorkspacesInput{MaxResults: aws.Int32(size)})
		wantCode(t, err, driver.ExValidation, http.StatusBadRequest)
	}
}

func TestSDKQueryLogging(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := newWorkspace(t, c).WorkspaceId

	destinations := func(threshold int64) []amptypes.LoggingDestination {
		return []amptypes.LoggingDestination{{
			CloudWatchLogs: &amptypes.CloudWatchLogDestination{LogGroupArn: aws.String(testLogGroup)},
			Filters:        &amptypes.LoggingFilter{QspThreshold: aws.Int64(threshold)},
		}}
	}

	_, err := c.DescribeQueryLoggingConfiguration(ctx, &awsamp.DescribeQueryLoggingConfigurationInput{WorkspaceId: id})
	wantCode(t, err, driver.ExResourceNotFound, http.StatusNotFound)

	create, err := c.CreateQueryLoggingConfiguration(ctx, &awsamp.CreateQueryLoggingConfigurationInput{WorkspaceId: id, Destinations: destinations(5)})
	must(t, err)
	wantStatus(t, "CreateQueryLoggingConfiguration", create.ResultMetadata, http.StatusAccepted)

	_, err = c.CreateQueryLoggingConfiguration(ctx, &awsamp.CreateQueryLoggingConfigurationInput{WorkspaceId: id, Destinations: destinations(5)})
	wantCode(t, err, driver.ExConflict, http.StatusConflict)

	_, err = c.UpdateQueryLoggingConfiguration(ctx, &awsamp.UpdateQueryLoggingConfigurationInput{WorkspaceId: id, Destinations: destinations(0)})
	must(t, err)

	got, err := c.DescribeQueryLoggingConfiguration(ctx, &awsamp.DescribeQueryLoggingConfigurationInput{WorkspaceId: id})
	must(t, err)

	q := got.QueryLoggingConfiguration
	if aws.ToString(q.Workspace) != aws.ToString(id) || len(q.Destinations) != 1 || aws.ToInt64(q.Destinations[0].Filters.QspThreshold) != 0 ||
		q.Destinations[0].Filters.QspThreshold == nil || q.CreatedAt == nil || q.Status.StatusCode != amptypes.QueryLoggingConfigurationStatusCodeActive {
		t.Fatalf("query logging = %+v", q)
	}

	_, err = c.DeleteQueryLoggingConfiguration(ctx, &awsamp.DeleteQueryLoggingConfigurationInput{WorkspaceId: id})
	must(t, err)
}

func TestSDKWorkspaceConfiguration(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := newWorkspace(t, c).WorkspaceId

	update, err := c.UpdateWorkspaceConfiguration(ctx, &awsamp.UpdateWorkspaceConfigurationInput{
		WorkspaceId:           id,
		RetentionPeriodInDays: aws.Int32(30),
		LimitsPerLabelSet: []amptypes.LimitsPerLabelSet{
			{LabelSet: map[string]string{"env": "prod"}, Limits: &amptypes.LimitsPerLabelSetEntry{MaxSeries: aws.Int64(10)}},
			{LabelSet: map[string]string{}, Limits: &amptypes.LimitsPerLabelSetEntry{MaxSeries: aws.Int64(0)}},
		},
	})
	must(t, err)
	wantStatus(t, "UpdateWorkspaceConfiguration", update.ResultMetadata, http.StatusAccepted)

	got, err := c.DescribeWorkspaceConfiguration(ctx, &awsamp.DescribeWorkspaceConfigurationInput{WorkspaceId: id})
	must(t, err)

	cfg := got.WorkspaceConfiguration
	if aws.ToInt32(cfg.RetentionPeriodInDays) != 30 || len(cfg.LimitsPerLabelSet) != 2 ||
		cfg.LimitsPerLabelSet[0].LabelSet["env"] != "prod" || aws.ToInt64(cfg.LimitsPerLabelSet[0].Limits.MaxSeries) != 10 ||
		cfg.Status.StatusCode != amptypes.WorkspaceConfigurationStatusCodeActive {
		t.Fatalf("configuration = %+v", cfg)
	}

	_, err = c.UpdateWorkspaceConfiguration(ctx, &awsamp.UpdateWorkspaceConfigurationInput{WorkspaceId: id})
	wantCode(t, err, driver.ExValidation, http.StatusBadRequest)
}

func TestSDKResourcePolicy(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := newWorkspace(t, c).WorkspaceId

	_, err := c.DescribeResourcePolicy(ctx, &awsamp.DescribeResourcePolicyInput{WorkspaceId: id})
	wantCode(t, err, driver.ExResourceNotFound, http.StatusNotFound)

	put, err := c.PutResourcePolicy(ctx, &awsamp.PutResourcePolicyInput{WorkspaceId: id, PolicyDocument: aws.String(testPolicy)})
	must(t, err)
	wantStatus(t, "PutResourcePolicy", put.ResultMetadata, http.StatusAccepted)

	got, err := c.DescribeResourcePolicy(ctx, &awsamp.DescribeResourcePolicyInput{WorkspaceId: id})
	must(t, err)

	if aws.ToString(got.PolicyDocument) != testPolicy || aws.ToString(got.RevisionId) != aws.ToString(put.RevisionId) ||
		got.PolicyStatus != amptypes.WorkspacePolicyStatusCodeActive {
		t.Fatalf("policy = %+v", got)
	}

	_, err = c.PutResourcePolicy(ctx, &awsamp.PutResourcePolicyInput{
		WorkspaceId: id, PolicyDocument: aws.String(testPolicy), RevisionId: aws.String("stale"),
	})
	wantCode(t, err, driver.ExConflict, http.StatusConflict)

	_, err = c.DeleteResourcePolicy(ctx, &awsamp.DeleteResourcePolicyInput{WorkspaceId: id, RevisionId: aws.String("stale")})
	wantCode(t, err, driver.ExConflict, http.StatusConflict)

	_, err = c.DeleteResourcePolicy(ctx, &awsamp.DeleteResourcePolicyInput{WorkspaceId: id, RevisionId: put.RevisionId})
	must(t, err)
}

func TestSDKAnomalyDetector(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := newWorkspace(t, c).WorkspaceId

	forest := &amptypes.AnomalyDetectorConfigurationMemberRandomCutForest{Value: amptypes.RandomCutForestConfiguration{
		Query:                       aws.String("avg(up)"),
		IgnoreNearExpectedFromAbove: &amptypes.IgnoreNearExpectedMemberRatio{Value: 0.2},
	}}

	create, err := c.CreateAnomalyDetector(ctx, &awsamp.CreateAnomalyDetectorInput{
		WorkspaceId: id, Alias: aws.String("a1"), Configuration: forest,
		MissingDataAction: &amptypes.AnomalyDetectorMissingDataActionMemberSkip{Value: true},
		Labels:            map[string]string{"env": "prod"}, Tags: map[string]string{"k": "v"},
	})
	must(t, err)
	wantStatus(t, "CreateAnomalyDetector", create.ResultMetadata, http.StatusAccepted)

	got, err := c.DescribeAnomalyDetector(ctx, &awsamp.DescribeAnomalyDetectorInput{WorkspaceId: id, AnomalyDetectorId: create.AnomalyDetectorId})
	must(t, err)

	d := got.AnomalyDetector

	rcf, ok := d.Configuration.(*amptypes.AnomalyDetectorConfigurationMemberRandomCutForest)
	if !ok || aws.ToString(rcf.Value.Query) != "avg(up)" || aws.ToInt32(rcf.Value.ShingleSize) != 8 {
		t.Fatalf("configuration = %+v", d.Configuration)
	}

	if ratio, ok := rcf.Value.IgnoreNearExpectedFromAbove.(*amptypes.IgnoreNearExpectedMemberRatio); !ok || ratio.Value != 0.2 {
		t.Fatalf("ignoreNearExpectedFromAbove = %+v", rcf.Value.IgnoreNearExpectedFromAbove)
	}

	if skip, ok := d.MissingDataAction.(*amptypes.AnomalyDetectorMissingDataActionMemberSkip); !ok || !skip.Value {
		t.Fatalf("missingDataAction = %+v", d.MissingDataAction)
	}

	if aws.ToInt32(d.EvaluationIntervalInSeconds) != 60 || d.Labels["env"] != "prod" || d.Tags["k"] != "v" || aws.ToString(d.Alias) != "a1" {
		t.Fatalf("detector = %+v", d)
	}

	_, err = c.PutAnomalyDetector(ctx, &awsamp.PutAnomalyDetectorInput{
		WorkspaceId: id, AnomalyDetectorId: create.AnomalyDetectorId, Configuration: forest, EvaluationIntervalInSeconds: aws.Int32(120),
	})
	must(t, err)

	list, err := c.ListAnomalyDetectors(ctx, &awsamp.ListAnomalyDetectorsInput{WorkspaceId: id, Alias: aws.String("a1")})
	must(t, err)

	if len(list.AnomalyDetectors) != 1 || aws.ToString(list.AnomalyDetectors[0].Arn) != aws.ToString(create.Arn) {
		t.Fatalf("list = %+v", list.AnomalyDetectors)
	}

	tags, err := c.ListTagsForResource(ctx, &awsamp.ListTagsForResourceInput{ResourceArn: create.Arn})
	must(t, err)

	if tags.Tags["k"] != "v" {
		t.Fatalf("tags = %v", tags.Tags)
	}

	_, err = c.DeleteAnomalyDetector(ctx, &awsamp.DeleteAnomalyDetectorInput{WorkspaceId: id, AnomalyDetectorId: create.AnomalyDetectorId})
	must(t, err)
	_, err = c.DescribeAnomalyDetector(ctx, &awsamp.DescribeAnomalyDetectorInput{WorkspaceId: id, AnomalyDetectorId: create.AnomalyDetectorId})
	wantCode(t, err, driver.ExResourceNotFound, http.StatusNotFound)
}

func TestSDKScraper(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	ws := newWorkspace(t, c)

	create, err := c.CreateScraper(ctx, &awsamp.CreateScraperInput{
		Alias:               aws.String("s1"),
		ScrapeConfiguration: &amptypes.ScrapeConfigurationMemberConfigurationBlob{Value: []byte(testScrape)},
		Source: &amptypes.SourceMemberEksConfiguration{Value: amptypes.EksConfiguration{
			ClusterArn: aws.String("arn:aws:eks:us-east-1:123456789012:cluster/c"), SubnetIds: []string{"subnet-1"},
		}},
		Destination: &amptypes.DestinationMemberAmpConfiguration{Value: amptypes.AmpConfiguration{WorkspaceArn: ws.Arn}},
		Tags:        map[string]string{"k": "v"},
	})
	must(t, err)
	wantStatus(t, "CreateScraper", create.ResultMetadata, http.StatusAccepted)

	err = awsamp.NewScraperActiveWaiter(c).Wait(ctx, &awsamp.DescribeScraperInput{ScraperId: create.ScraperId}, 1e9)
	must(t, err)

	got, err := c.DescribeScraper(ctx, &awsamp.DescribeScraperInput{ScraperId: create.ScraperId})
	must(t, err)

	blob, ok := got.Scraper.ScrapeConfiguration.(*amptypes.ScrapeConfigurationMemberConfigurationBlob)
	if !ok || string(blob.Value) != testScrape {
		t.Fatalf("scrapeConfiguration = %+v", got.Scraper.ScrapeConfiguration)
	}

	source, ok := got.Scraper.Source.(*amptypes.SourceMemberEksConfiguration)
	if !ok || len(source.Value.SubnetIds) != 1 || aws.ToString(got.Scraper.RoleArn) == "" || got.Scraper.LastModifiedAt == nil {
		t.Fatalf("scraper = %+v", got.Scraper)
	}

	_, err = c.UpdateScraper(ctx, &awsamp.UpdateScraperInput{ScraperId: create.ScraperId, Alias: aws.String("s2")})
	must(t, err)

	list, err := c.ListScrapers(ctx, &awsamp.ListScrapersInput{Filters: map[string][]string{"alias": {"s2", "zz"}}, MaxResults: aws.Int32(5)})
	must(t, err)

	if len(list.Scrapers) != 1 || aws.ToString(list.Scrapers[0].Alias) != "s2" {
		t.Fatalf("list = %+v", list.Scrapers)
	}

	_, err = c.UpdateScraperLoggingConfiguration(ctx, &awsamp.UpdateScraperLoggingConfigurationInput{
		ScraperId:          create.ScraperId,
		LoggingDestination: &amptypes.ScraperLoggingDestinationMemberCloudWatchLogs{Value: amptypes.CloudWatchLogDestination{LogGroupArn: aws.String(testLogGroup)}},
		ScraperComponents: []amptypes.ScraperComponent{{
			Type: amptypes.ScraperComponentTypeCollector, Config: &amptypes.ComponentConfig{Options: map[string]string{"a": "b"}},
		}},
	})
	must(t, err)

	logging, err := c.DescribeScraperLoggingConfiguration(ctx, &awsamp.DescribeScraperLoggingConfigurationInput{ScraperId: create.ScraperId})
	must(t, err)

	if len(logging.ScraperComponents) != 1 || logging.ScraperComponents[0].Config.Options["a"] != "b" || logging.LoggingDestination == nil {
		t.Fatalf("scraper logging = %+v", logging)
	}

	_, err = c.DeleteScraperLoggingConfiguration(ctx, &awsamp.DeleteScraperLoggingConfigurationInput{ScraperId: create.ScraperId})
	must(t, err)

	del, err := c.DeleteScraper(ctx, &awsamp.DeleteScraperInput{ScraperId: create.ScraperId})
	must(t, err)

	if del.Status.StatusCode != amptypes.ScraperStatusCodeDeleting {
		t.Fatalf("delete status = %s", del.Status.StatusCode)
	}

	err = awsamp.NewScraperDeletedWaiter(c).Wait(ctx, &awsamp.DescribeScraperInput{ScraperId: create.ScraperId}, 1e9)
	must(t, err)

	def, err := c.GetDefaultScraperConfiguration(ctx, &awsamp.GetDefaultScraperConfigurationInput{})
	must(t, err)

	if !strings.HasPrefix(string(def.Configuration), "global:") {
		t.Fatalf("default configuration = %s", def.Configuration)
	}
}

// TestSDKClientToken checks the 1-64 length and [!-~]+ pattern of clientToken, in
// the body and, for a DELETE, in the query.
func TestSDKClientToken(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	ws := newWorkspace(t, c)

	for _, bad := range []string{"", strings.Repeat("a", 65), "has space", "caf\u00e9"} {
		token := aws.String(bad)

		_, err := c.CreateWorkspace(ctx, &awsamp.CreateWorkspaceInput{ClientToken: token})
		wantCode(t, err, "ValidationException", http.StatusBadRequest)
		_, err = c.UpdateWorkspaceAlias(ctx, &awsamp.UpdateWorkspaceAliasInput{WorkspaceId: ws.WorkspaceId, Alias: aws.String("x"), ClientToken: token})
		wantCode(t, err, "ValidationException", http.StatusBadRequest)
		_, err = c.DeleteWorkspace(ctx, &awsamp.DeleteWorkspaceInput{WorkspaceId: ws.WorkspaceId, ClientToken: token})
		wantCode(t, err, "ValidationException", http.StatusBadRequest)
	}

	_, err := c.DeleteWorkspace(ctx, &awsamp.DeleteWorkspaceInput{WorkspaceId: ws.WorkspaceId, ClientToken: aws.String(strings.Repeat("~", 64))})
	must(t, err)
}

// TestKafkaExporterWire covers the exporter the pinned SDK has no type for.
func TestKafkaExporterWire(t *testing.T) {
	m := aps.New(config.NewOptions())
	h := apssrv.New(m)

	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))

		return w
	}

	w := do(http.MethodPost, "/scrapers", `{"scrapeConfiguration":{"configurationBlob":"c2NyYXBlX2NvbmZpZ3M6IFt7am9iX25hbWU6IGthZmthLWV4cG9ydGVyfV0="},`+
		`"source":{"vpcConfiguration":{"subnetIds":["subnet-1"],"securityGroupIds":["sg-1"]}},`+
		`"destination":{"cloudWatchConfiguration":{"datasetArn":"arn:aws:cloudwatch:us-east-1:123456789012:dataset/default"}},`+
		`"exporters":[{"kafkaConfiguration":{"clusterArn":"arn:aws:kafka:us-east-1:123456789012:cluster/k/1","topicFilter":"^a$"}}]}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}

	w = do(http.MethodGet, "/scrapers", "")
	for _, want := range []string{`"kafkaConfiguration":{`, `"topicFilter":"^a$"`, `"cloudWatchConfiguration":{`, `"vpcConfiguration":{`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("list misses %s: %s", want, w.Body)
		}
	}

	if w = do(http.MethodPost, "/scrapers", `{`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "CANNOT_PARSE") {
		t.Errorf("malformed body = %d %s", w.Code, w.Body)
	}
}

// failing answers DescribeWorkspace with a fixed error.
type failing struct {
	driver.APS
	err error
}

func (f failing) DescribeWorkspace(context.Context, string) (*driver.Workspace, error) {
	return nil, f.err
}

// TestUntaggedErrors covers errors that carry only a canonical code, such as
// injected throttling.
func TestUntaggedErrors(t *testing.T) {
	for _, tc := range []struct {
		code   cerrors.Code
		want   string
		status int
	}{
		{cerrors.Throttled, driver.ExThrottling, http.StatusTooManyRequests},
		{cerrors.PermissionDenied, driver.ExAccessDenied, http.StatusForbidden},
		{cerrors.ResourceExhausted, driver.ExServiceQuotaExceeded, http.StatusPaymentRequired},
		{cerrors.Internal, driver.ExInternalServer, http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		apssrv.New(failing{err: cerrors.New(tc.code, "x")}).
			ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workspaces/ws-1", nil))

		if w.Code != tc.status || w.Header().Get("X-Amzn-Errortype") != tc.want {
			t.Errorf("%v = %d %s, want %d %s", tc.code, w.Code, w.Header().Get("X-Amzn-Errortype"), tc.status, tc.want)
		}
	}
}
