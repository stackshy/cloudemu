package aws_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsapigw "github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	awsapigwv2 "github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const (
	regionWest = "us-west-2"
	regionEast = "us-east-1"
)

// newMuxServer builds a multi-region mux as the assembly layer does: a
// default-region base provider owning the shared global services, and a factory
// that builds a fresh regional provider sharing them on first touch, and fronts
// it with an httptest server.
func newMuxServer(t *testing.T) *httptest.Server {
	t.Helper()

	base := cloudemu.NewAWS()
	globals := base.Globals()

	buildServer := func(p *awsprovider.Provider) http.Handler {
		return awsserver.New(awsserver.DriversFrom(p))
	}
	newRegional := func(region string) awsserver.RegionEntry {
		p := awsprovider.NewRegional(globals, config.WithRegion(region))

		return awsserver.RegionEntry{Server: buildServer(p), Provider: p}
	}

	mux := awsserver.NewRegionMux(base.Region,
		awsserver.RegionEntry{Server: buildServer(base), Provider: base}, newRegional)

	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	return ts
}

// regionCfg returns an aws.Config signed for region and pointed at url. The SDK
// stamps region into the SigV4 credential scope, which the mux reads to route.
func regionCfg(t *testing.T, url, region string) aws.Config {
	t.Helper()

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	cfg.BaseEndpoint = aws.String(url)

	return cfg
}

func TestWireRegionIsolationDynamoDB(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	west := awsdynamodb.NewFromConfig(regionCfg(t, ts.URL, regionWest))
	east := awsdynamodb.NewFromConfig(regionCfg(t, ts.URL, regionEast))

	if _, err := west.CreateTable(ctx, &awsdynamodb.CreateTableInput{
		TableName:   aws.String("orders"),
		BillingMode: ddbtypes.BillingModePayPerRequest,
		AttributeDefinitions: []ddbtypes.AttributeDefinition{
			{AttributeName: aws.String("id"), AttributeType: ddbtypes.ScalarAttributeTypeS},
		},
		KeySchema: []ddbtypes.KeySchemaElement{
			{AttributeName: aws.String("id"), KeyType: ddbtypes.KeyTypeHash},
		},
	}); err != nil {
		t.Fatalf("west CreateTable: %v", err)
	}

	eastTables, err := east.ListTables(ctx, &awsdynamodb.ListTablesInput{})
	if err != nil {
		t.Fatalf("east ListTables: %v", err)
	}
	if len(eastTables.TableNames) != 0 {
		t.Fatalf("east ListTables = %v, want empty (isolation)", eastTables.TableNames)
	}

	westTables, err := west.ListTables(ctx, &awsdynamodb.ListTablesInput{})
	if err != nil {
		t.Fatalf("west ListTables: %v", err)
	}
	if len(westTables.TableNames) != 1 || westTables.TableNames[0] != "orders" {
		t.Fatalf("west ListTables = %v, want [orders]", westTables.TableNames)
	}
}

func TestWireRegionIsolationSQS(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	west := awssqs.NewFromConfig(regionCfg(t, ts.URL, regionWest))
	east := awssqs.NewFromConfig(regionCfg(t, ts.URL, regionEast))

	if _, err := west.CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("jobs")}); err != nil {
		t.Fatalf("west CreateQueue: %v", err)
	}

	if _, err := east.GetQueueUrl(ctx, &awssqs.GetQueueUrlInput{QueueName: aws.String("jobs")}); err == nil {
		t.Fatal("east GetQueueUrl(jobs) succeeded, want error (isolation)")
	}

	if _, err := west.GetQueueUrl(ctx, &awssqs.GetQueueUrlInput{QueueName: aws.String("jobs")}); err != nil {
		t.Fatalf("west GetQueueUrl(jobs): %v", err)
	}
}

func TestWireRegionIsolationEC2(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	west := awsec2.NewFromConfig(regionCfg(t, ts.URL, regionWest))
	east := awsec2.NewFromConfig(regionCfg(t, ts.URL, regionEast))

	if _, err := west.RunInstances(ctx, &awsec2.RunInstancesInput{
		ImageId: aws.String("ami-123"), MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
	}); err != nil {
		t.Fatalf("west RunInstances: %v", err)
	}

	eastOut, err := east.DescribeInstances(ctx, &awsec2.DescribeInstancesInput{})
	if err != nil {
		t.Fatalf("east DescribeInstances: %v", err)
	}
	if n := countInstances(eastOut); n != 0 {
		t.Fatalf("east DescribeInstances = %d instances, want 0 (isolation)", n)
	}

	westOut, err := west.DescribeInstances(ctx, &awsec2.DescribeInstancesInput{})
	if err != nil {
		t.Fatalf("west DescribeInstances: %v", err)
	}
	if n := countInstances(westOut); n != 1 {
		t.Fatalf("west DescribeInstances = %d instances, want 1", n)
	}
}

func countInstances(out *awsec2.DescribeInstancesOutput) int {
	n := 0
	for _, r := range out.Reservations {
		n += len(r.Instances)
	}

	return n
}

func TestWireRegionIsolationLambda(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	west := awslambda.NewFromConfig(regionCfg(t, ts.URL, regionWest))
	east := awslambda.NewFromConfig(regionCfg(t, ts.URL, regionEast))

	if _, err := west.CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("fn"),
		Runtime:      lambdatypes.RuntimePython312,
		Role:         aws.String("arn:aws:iam::123456789012:role/r"),
		Handler:      aws.String("index.handler"),
		Code:         &lambdatypes.FunctionCode{ZipFile: []byte("x")},
	}); err != nil {
		t.Fatalf("west CreateFunction: %v", err)
	}

	eastFns, err := east.ListFunctions(ctx, &awslambda.ListFunctionsInput{})
	if err != nil {
		t.Fatalf("east ListFunctions: %v", err)
	}
	if len(eastFns.Functions) != 0 {
		t.Fatalf("east ListFunctions = %d, want 0 (isolation)", len(eastFns.Functions))
	}

	westFns, err := west.ListFunctions(ctx, &awslambda.ListFunctionsInput{})
	if err != nil {
		t.Fatalf("west ListFunctions: %v", err)
	}
	if len(westFns.Functions) != 1 {
		t.Fatalf("west ListFunctions = %d, want 1", len(westFns.Functions))
	}
}

// TestWireGlobalSharedIAM proves IAM is global: a user created via one region is
// visible via another.
func TestWireGlobalSharedIAM(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	east := awsiam.NewFromConfig(regionCfg(t, ts.URL, regionEast))
	eu := awsiam.NewFromConfig(regionCfg(t, ts.URL, "eu-west-1"))

	if _, err := east.CreateUser(ctx, &awsiam.CreateUserInput{UserName: aws.String("alice")}); err != nil {
		t.Fatalf("east CreateUser: %v", err)
	}

	if _, err := eu.GetUser(ctx, &awsiam.GetUserInput{UserName: aws.String("alice")}); err != nil {
		t.Fatalf("eu GetUser(alice) = %v, want found (IAM is global)", err)
	}
}

// TestWireS3GlobalNameUniqueness proves a bucket name taken in one region cannot
// be created in another (S3's global namespace).
func TestWireS3GlobalNameUniqueness(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	s3opt := func(o *awss3.Options) { o.UsePathStyle = true }
	east := awss3.NewFromConfig(regionCfg(t, ts.URL, regionEast), s3opt)
	west := awss3.NewFromConfig(regionCfg(t, ts.URL, regionWest), s3opt)

	if _, err := east.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("dup-name")}); err != nil {
		t.Fatalf("east CreateBucket: %v", err)
	}

	if _, err := west.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("dup-name")}); err == nil {
		t.Fatal("west CreateBucket(dup-name) succeeded, want BucketAlreadyExists (global namespace)")
	}
}

// getWithHost sends an unsigned GET to url with the given Host header, as a
// client invoking an API does.
func getWithHost(t *testing.T, url, host string) (status int, body string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Host = host

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", host, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", host, err)
	}

	return resp.StatusCode, string(raw)
}

// TestWireUnsignedHTTPAPIInvokeReachesItsRegion proves an unsigned execute-api
// request reaches a quick-created HTTP API, and its Lambda, outside the default
// region, with and without the region in the Host.
func TestWireUnsignedHTTPAPIInvokeReachesItsRegion(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()
	cfg := regionCfg(t, ts.URL, regionWest)

	fn, err := awslambda.NewFromConfig(cfg).CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("hello"),
		Runtime:      lambdatypes.RuntimePython312,
		Handler:      aws.String("app.handler"),
		Role:         aws.String("arn:aws:iam::000000000000:role/r"),
		Code:         &lambdatypes.FunctionCode{ZipFile: []byte("zip")},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	api, err := awsapigwv2.NewFromConfig(cfg).CreateApi(ctx, &awsapigwv2.CreateApiInput{
		Name:         aws.String("a"),
		ProtocolType: apigwv2types.ProtocolTypeHttp,
		Target:       fn.FunctionArn,
	})
	if err != nil {
		t.Fatalf("CreateApi: %v", err)
	}

	for _, suffix := range []string{"localhost", regionWest + ".amazonaws.com"} {
		host := aws.ToString(api.ApiId) + ".execute-api." + suffix

		// The emulated function echoes the event it was invoked with.
		status, body := getWithHost(t, ts.URL+"/hello", host)
		if status != http.StatusOK || !strings.Contains(body, `"rawPath":"/hello"`) {
			t.Errorf("GET %s/hello = %d %s, want 200 with the Lambda event", host, status, body)
		}
	}
}

// TestWireUnsignedRESTAPIInvokeReachesItsRegion proves the same for a REST API:
// the default region would answer 404 or 403 for an API it does not have.
func TestWireUnsignedRESTAPIInvokeReachesItsRegion(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()
	client := awsapigw.NewFromConfig(regionCfg(t, ts.URL, regionWest))

	api, err := client.CreateRestApi(ctx, &awsapigw.CreateRestApiInput{Name: aws.String("a")})
	if err != nil {
		t.Fatalf("CreateRestApi: %v", err)
	}

	if _, err := client.PutMethod(ctx, &awsapigw.PutMethodInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String(http.MethodGet), AuthorizationType: aws.String("NONE"),
	}); err != nil {
		t.Fatalf("PutMethod: %v", err)
	}

	if _, err := client.PutIntegration(ctx, &awsapigw.PutIntegrationInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String(http.MethodGet),
		Type: apigwtypes.IntegrationTypeMock, RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`},
	}); err != nil {
		t.Fatalf("PutIntegration: %v", err)
	}

	if _, err := client.PutMethodResponse(ctx, &awsapigw.PutMethodResponseInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String(http.MethodGet), StatusCode: aws.String("200"),
	}); err != nil {
		t.Fatalf("PutMethodResponse: %v", err)
	}

	if _, err := client.PutIntegrationResponse(ctx, &awsapigw.PutIntegrationResponseInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String(http.MethodGet), StatusCode: aws.String("200"),
	}); err != nil {
		t.Fatalf("PutIntegrationResponse: %v", err)
	}

	if _, err := client.CreateDeployment(ctx, &awsapigw.CreateDeploymentInput{
		RestApiId: api.Id, StageName: aws.String("prod"),
	}); err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}

	host := aws.ToString(api.Id) + ".execute-api." + regionWest + ".amazonaws.com"
	if status, body := getWithHost(t, ts.URL+"/prod", host); status != http.StatusOK {
		t.Fatalf("GET %s/prod = %d %s, want 200", host, status, body)
	}
}
