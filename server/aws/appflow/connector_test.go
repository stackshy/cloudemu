package appflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsappflow "github.com/aws/aws-sdk-go-v2/service/appflow"
	aftypes "github.com/aws/aws-sdk-go-v2/service/appflow/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// cloudClient serves a whole provider, so cross-service wiring is exercised.
func cloudClient(t *testing.T, opts ...config.Option) (*awsprovider.Provider, *awsappflow.Client) {
	t.Helper()

	cloud := cloudemu.NewAWS(opts...)
	ts := httptest.NewServer(awsserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	return cloud, awsappflow.New(awsappflow.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
		Credentials: sdkconfig.AWS("", "", "test", "test", "").Credentials,
	})
}

func TestSDKRunReportsReachEventBridgeAndCloudWatch(t *testing.T) {
	ctx := context.Background()
	cloud, c := cloudClient(t)

	q, err := cloud.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "runs"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := cloud.EventBridge.PutRule(ctx, &ebdriver.RuleConfig{
		Name:         "runs",
		EventPattern: `{"source":["aws.appflow"],"detail-type":["AppFlow End Flow Run Report"],"detail":{"status":["Execution Successful"]}}`,
	}); err != nil {
		t.Fatal(err)
	}

	if err := cloud.EventBridge.PutTargets(ctx, "", "runs", []ebdriver.Target{{ID: "q", ARN: q.ARN}}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.CreateFlow(ctx, s3FlowInput("od", "x")); err != nil {
		t.Fatal(err)
	}

	if d := describe(t, c, "od"); d.LastRunExecutionDetails != nil || aws.ToInt64(d.SchemaVersion) != 1 {
		t.Fatalf("before a run: details %+v, schemaVersion %d", d.LastRunExecutionDetails, aws.ToInt64(d.SchemaVersion))
	}

	run, err := c.StartFlow(ctx, &awsappflow.StartFlowInput{FlowName: aws.String("od")})
	if err != nil {
		t.Fatal(err)
	}

	if !regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`).MatchString(aws.ToString(run.ExecutionId)) {
		t.Errorf("executionId %q is not a UUID", aws.ToString(run.ExecutionId))
	}

	d := describe(t, c, "od").LastRunExecutionDetails
	if d == nil || d.MostRecentExecutionStatus != aftypes.ExecutionStatusSuccessful || d.MostRecentExecutionTime == nil {
		t.Fatalf("lastRunExecutionDetails = %+v", d)
	}

	msgs, err := cloud.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("messages = %d, err %v", len(msgs), err)
	}

	var ev struct {
		Detail map[string]string `json:"detail"`
	}
	if err := json.Unmarshal([]byte(msgs[0].Body), &ev); err != nil {
		t.Fatal(err)
	}

	if ev.Detail["execution-id"] != aws.ToString(run.ExecutionId) || ev.Detail["destination-object"] != "s3://cloudemu-dest" {
		t.Fatalf("detail = %v", ev.Detail)
	}

	now := time.Now()

	res, err := cloud.CloudWatch.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "AWS/AppFlow", MetricName: "FlowExecutionsSucceeded", Dimensions: map[string]string{"FlowName": "od"},
		StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 60, Stat: "Sum",
	})
	if err != nil || len(res.Values) != 1 || res.Values[0] != 1 {
		t.Fatalf("FlowExecutionsSucceeded = %+v, err %v", res, err)
	}
}

func TestSDKCancelFlowExecutions(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	_, c := cloudClient(t, config.WithClock(clk), config.WithAsyncSettle())

	if _, err := c.CreateFlow(ctx, s3FlowInput("od", "x")); err != nil {
		t.Fatal(err)
	}

	run, err := c.StartFlow(ctx, &awsappflow.StartFlowInput{FlowName: aws.String("od")})
	if err != nil {
		t.Fatal(err)
	}

	out, err := c.CancelFlowExecutions(ctx, &awsappflow.CancelFlowExecutionsInput{
		FlowName: aws.String("od"), ExecutionIds: []string{aws.ToString(run.ExecutionId), "other"},
	})
	if err != nil || len(out.InvalidExecutions) != 1 || out.InvalidExecutions[0] != "other" {
		t.Fatalf("cancel = %+v, err %v", out, err)
	}

	for _, want := range []aftypes.ExecutionStatus{aftypes.ExecutionStatusCancelstarted, aftypes.ExecutionStatusCanceled} {
		recs, err := c.DescribeFlowExecutionRecords(ctx, &awsappflow.DescribeFlowExecutionRecordsInput{FlowName: aws.String("od")})
		if err != nil || recs.FlowExecutions[0].ExecutionStatus != want {
			t.Fatalf("records = %+v, err %v; want %s", recs, err, want)
		}

		clk.Advance(time.Minute)
	}

	_, err = c.CancelFlowExecutions(ctx, &awsappflow.CancelFlowExecutionsInput{FlowName: aws.String("missing")})

	var nf *aftypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("missing flow: %v", err)
	}
}

// connectorHandler speaks the custom connector protocol like a function built with
// the AppFlow Custom Connector SDK.
func connectorHandler(_ context.Context, payload []byte) ([]byte, error) {
	var req struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}

	switch req.Type {
	case "DescribeConnectorConfigurationRequest":
		return []byte(`{"isSuccess":true,"connectorName":"Sample","connectorOwner":"Me","connectorVersion":"1.0",
			"connectorModes":["SOURCE","DESTINATION"],"supportedApiVersions":["v1"],"supportedTriggerTypes":["ONDEMAND"],
			"authenticationConfig":{"isApiKeyAuthSupported":true}}`), nil
	case "ListEntitiesRequest":
		return []byte(`{"isSuccess":true,"entities":[{"entityIdentifier":"Account","label":"Account","hasNestedEntities":false}]}`), nil
	case "DescribeEntityRequest":
		return []byte(`{"isSuccess":true,"entityDefinition":{"entity":{"entityIdentifier":"Account","hasNestedEntities":false},
			"fields":[{"fieldName":"Id","dataType":"String","isPrimaryKey":true,"filterOperators":["EQUAL_TO"],
			"readProperties":{"isQueryable":true}}]}}`), nil
	default:
		return nil, errors.New("unsupported request " + req.Type)
	}
}

func registerSample(t *testing.T, cloud *awsprovider.Provider, c *awsappflow.Client) string {
	t.Helper()

	ctx := context.Background()

	fn, err := cloud.Lambda.CreateFunction(ctx, serverlessdriver.FunctionConfig{Name: "conn", Runtime: "python3.12", Handler: "a.b"})
	if err != nil {
		t.Fatal(err)
	}

	cloud.Lambda.RegisterHandler("conn", connectorHandler)

	out, err := c.RegisterConnector(ctx, &awsappflow.RegisterConnectorInput{
		ConnectorLabel: aws.String("sample"), ConnectorProvisioningType: aftypes.ConnectorProvisioningTypeLambda,
		ConnectorProvisioningConfig: provisioning(fn.ARN), Description: aws.String("demo"),
	})
	if err != nil {
		t.Fatalf("RegisterConnector: %v", err)
	}

	return aws.ToString(out.ConnectorArn)
}

func provisioning(arn string) *aftypes.ConnectorProvisioningConfig {
	return &aftypes.ConnectorProvisioningConfig{Lambda: &aftypes.LambdaConnectorProvisioningConfig{LambdaArn: aws.String(arn)}}
}

func TestSDKCustomConnector(t *testing.T) {
	ctx := context.Background()
	cloud, c := cloudClient(t)
	arn := registerSample(t, cloud, c)

	list, err := c.ListConnectors(ctx, &awsappflow.ListConnectorsInput{})
	if err != nil || len(list.Connectors) != 1 || aws.ToString(list.Connectors[0].ConnectorName) != "Sample" ||
		list.Connectors[0].RegisteredAt == nil {
		t.Fatalf("ListConnectors = %+v, err %v", list, err)
	}

	desc, err := c.DescribeConnector(ctx, &awsappflow.DescribeConnectorInput{
		ConnectorType: aftypes.ConnectorTypeCustomconnector, ConnectorLabel: aws.String("sample"),
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := desc.ConnectorConfiguration
	if aws.ToString(cfg.ConnectorArn) != arn || !cfg.CanUseAsDestination || cfg.RegisteredAt == nil ||
		!cfg.AuthenticationConfig.IsApiKeyAuthSupported || cfg.ConnectorProvisioningConfig.Lambda == nil {
		t.Fatalf("DescribeConnector = %+v", cfg)
	}

	if _, err := c.CreateConnectorProfile(ctx, &awsappflow.CreateConnectorProfileInput{
		ConnectorProfileName: aws.String("p1"), ConnectorType: aftypes.ConnectorTypeCustomconnector,
		ConnectorLabel: aws.String("sample"), ConnectionMode: aftypes.ConnectionModePublic,
		ConnectorProfileConfig: &aftypes.ConnectorProfileConfig{ConnectorProfileProperties: &aftypes.ConnectorProfileProperties{}},
	}); err != nil {
		t.Fatal(err)
	}

	ents, err := c.ListConnectorEntities(ctx, &awsappflow.ListConnectorEntitiesInput{ConnectorProfileName: aws.String("p1")})
	if err != nil || len(ents.ConnectorEntityMap["Objects"]) != 1 {
		t.Fatalf("ListConnectorEntities = %+v, err %v", ents, err)
	}

	ent, err := c.DescribeConnectorEntity(ctx, &awsappflow.DescribeConnectorEntityInput{
		ConnectorEntityName: aws.String("Account"), ConnectorProfileName: aws.String("p1"),
	})
	if err != nil || len(ent.ConnectorEntityFields) != 1 || !ent.ConnectorEntityFields[0].SourceProperties.IsQueryable ||
		aws.ToString(ent.ConnectorEntityFields[0].SupportedFieldTypeDetails.V1.FieldType) != "String" {
		t.Fatalf("DescribeConnectorEntity = %+v, err %v", ent, err)
	}

	upd, err := c.UpdateConnectorRegistration(ctx, &awsappflow.UpdateConnectorRegistrationInput{
		ConnectorLabel: aws.String("sample"), Description: aws.String("newer"),
	})
	if err != nil || aws.ToString(upd.ConnectorArn) != arn {
		t.Fatalf("UpdateConnectorRegistration = %+v, err %v", upd, err)
	}

	_, err = c.UnregisterConnector(ctx, &awsappflow.UnregisterConnectorInput{ConnectorLabel: aws.String("sample")})

	var conflict *aftypes.ConflictException
	if !errors.As(err, &conflict) {
		t.Fatalf("unregister in-use connector: %v", err)
	}

	if _, err := c.UnregisterConnector(ctx, &awsappflow.UnregisterConnectorInput{
		ConnectorLabel: aws.String("sample"), ForceDelete: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSDKConnectorErrors(t *testing.T) {
	ctx := context.Background()
	_, c := cloudClient(t)

	_, err := c.RegisterConnector(ctx, &awsappflow.RegisterConnectorInput{
		ConnectorLabel:              aws.String("sample"),
		ConnectorProvisioningConfig: provisioning("arn:aws:lambda:us-east-1:123456789012:function:gone"),
	})

	var nf *aftypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("missing function: %v", err)
	}

	_, err = c.ListConnectorEntities(ctx, &awsappflow.ListConnectorEntitiesInput{ConnectorType: aftypes.ConnectorTypeS3})

	var server *aftypes.ConnectorServerException
	if !errors.As(err, &server) {
		t.Fatalf("built-in connector entities: %v", err)
	}

	_, err = c.DescribeConnector(ctx, &awsappflow.DescribeConnectorInput{ConnectorType: aftypes.ConnectorTypeCustomconnector})

	var invalid *aftypes.ValidationException
	if !errors.As(err, &invalid) {
		t.Fatalf("custom connector without a label: %v", err)
	}
}

// TestSDKDescribeConnectorsCoversEveryType keeps the built-in list in step with the
// connector types the SDK knows.
func TestSDKDescribeConnectorsCoversEveryType(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	got := map[string]aftypes.ConnectorConfiguration{}

	p := awsappflow.NewDescribeConnectorsPaginator(c, &awsappflow.DescribeConnectorsInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		if len(page.Connectors) != len(page.ConnectorConfigurations) {
			t.Fatalf("%d details for %d configurations", len(page.Connectors), len(page.ConnectorConfigurations))
		}

		for k, v := range page.ConnectorConfigurations {
			got[k] = v
		}
	}

	for _, ct := range aftypes.ConnectorType("").Values() {
		if _, ok := got[string(ct)]; !ok && ct != aftypes.ConnectorTypeCustomconnector {
			t.Errorf("%s is not described", ct)
		}
	}

	sf := got["Salesforce"]
	if len(sf.SupportedTriggerTypes) != 3 || sf.ConnectorMetadata == nil || len(sf.ConnectorMetadata.Salesforce.OAuthScopes) != 3 {
		t.Fatalf("Salesforce = %+v", sf)
	}
}
