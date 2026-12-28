# CloudEmu inside a Go test

In a Go test you don't need a separate server. Start CloudEmu in the test itself and point your real SDK client at it. The test needs no container and no fixed port, and every test can have a cloud of its own.

```bash
go get github.com/stackshy/cloudemu/v2     # Go 1.25 or later
```

Import CloudEmu only from test files, never from the code you ship. If your app is already running, or isn't written in Go, use [the server](server.md) instead.

## AWS

```go
import (
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func TestUpload(t *testing.T) {
	ctx := t.Context()

	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	defer ts.Close()

	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
		o.UsePathStyle = true
	})

	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("photos")}); err != nil {
		t.Fatal(err)
	}
	// call your own code with this client
}
```

`NewFromProvider` serves every AWS service. The other clouds have the same function.

If your own code creates the client, let it read the address from a variable ([how](getting-started.md#keep-production-as-it-is)) and set that in the test: `t.Setenv("CLOUDEMU_ENDPOINT", ts.URL)`.

## Google Cloud

```go
ts := httptest.NewServer(gcpserver.NewFromProvider(
	cloudemu.NewGCP(config.WithProjectID("my-project"))))
defer ts.Close()

client, err := storage.NewClient(ctx,
	option.WithEndpoint(ts.URL+"/storage/v1/"),
	option.WithoutAuthentication())
```

Only Cloud Storage needs `/storage/v1/`. Other clients take `ts.URL`.

`gcpserver` is `github.com/stackshy/cloudemu/v2/server/gcp`, and `config` is `github.com/stackshy/cloudemu/v2/config`.

A project has to exist before you can use it. The one you name here does. Add more with `config.WithGCPProjects("team-a")`.

## Azure

The Azure SDK only talks HTTPS, so use `NewTLSServer`, and give the SDK the HTTP client that trusts it:

```go
const sub = "11111111-2222-3333-4444-555555555555"

ts := httptest.NewTLSServer(azureserver.NewFromProvider(
	cloudemu.NewAzure(config.WithAzureSubscriptions(sub))))
defer ts.Close()

opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
	Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
		cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
	}},
	Transport: ts.Client(),
}}

groups, err := armresources.NewResourceGroupsClient(sub, fakeCred{}, opts)
```

The SDK wants a credential. Any will do:

```go
type fakeCred struct{}

func (fakeCred) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "test", ExpiresOn: time.Now().Add(time.Hour)}, nil
}
```

A subscription you didn't name gives a 404 `SubscriptionNotFound`, as on Azure.

## Databricks

Databricks lives on the Azure server:

```go
ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
defer ts.Close()

w, err := databricks.NewWorkspaceClient(&databricks.Config{
	Host:        ts.URL,
	Token:       "test",
	Credentials: config.PatCredentials{},
})
```

Here `config` is `github.com/databricks/databricks-sdk-go/config`.

You land in a default workspace, which you don't have to create. To use one you made through ARM, set the host to its `workspaceUrl`, or send its ID in the header `X-Databricks-Azure-Workspace-Resource-Id`. Workspaces in the same region share one Unity Catalog metastore. Deleting a workspace deletes what is in it, but not the metastore.

## Only some services

If you want everything but a few services to fail, list the ones you use:

```go
srv := awsserver.New(awsserver.Drivers{S3: aws.S3, DynamoDB: aws.DynamoDB})
```

`aws` is what `cloudemu.NewAWS()` gave you. Built like this, the Azure server accepts any subscription ID, unless you also set `Subscriptions`.

## Add a service we don't have

Put your own handler in front, and pass everything else on:

```go
emu := awsserver.NewFromProvider(cloudemu.NewAWS())

ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/my/v1/") {
		myService(w, r)
		return
	}
	emu.ServeHTTP(w, r)
}))
```

If others could use it too, we'd love a pull request. [Architecture details](architecture-details.md) shows how a service is built.

## Without an SDK

Go code can also call the services directly. There is no HTTP at all:

```go
cloud := cloudemu.NewAWS()

err := cloud.S3.CreateBucket(ctx, "photos")
err = cloud.S3.PutObject(ctx, "photos", "hello.txt", []byte("Hello!"), "text/plain", nil)

obj, err := cloud.S3.GetObject(ctx, "photos", "hello.txt")
fmt.Printf("%s (%d bytes)\n", obj.Data, obj.Info.Size) // Hello! (6 bytes)
```

`NewAzure`, `NewGCP` and `NewOCI` make the other clouds. Each one is a struct with a field per service, such as `cloud.EC2` or `gcp.PubSub`, and your editor lists them all. The same kind of service has the same methods in every cloud: `CreateBucket` works on `aws.S3`, `azure.BlobStorage` and `gcp.GCS`.

A machine and a table:

```go
import (
	cdriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	ddriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

vms, err := cloud.EC2.RunInstances(ctx, cdriver.InstanceConfig{
	ImageID:      "ami-12345678",
	InstanceType: "t2.micro",
	Tags:         map[string]string{"Name": "my-server"},
}, 1)
fmt.Println(vms[0].ID, vms[0].State)

err = cloud.DynamoDB.CreateTable(ctx, ddriver.TableConfig{
	Name: "users", PartitionKey: "id", SortKey: "email",
})
err = cloud.DynamoDB.PutItem(ctx, "users", map[string]any{
	"id": "u1", "email": "ada@example.com", "name": "Ada",
})
result, err := cloud.DynamoDB.Query(ctx, ddriver.QueryInput{
	Table: "users",
	KeyCondition: ddriver.KeyCondition{
		PartitionKey: "id", PartitionVal: "u1",
		SortOp: "BEGINS_WITH", SortVal: "ada",
	},
})
fmt.Println(result.Count) // 1
```

Every cloud returns the same error codes, so you can check them without knowing which cloud it was:

```go
import cerrors "github.com/stackshy/cloudemu/v2/errors"

_, err := cloud.S3.GetObject(ctx, "no-such-bucket", "key")
missing := cerrors.IsNotFound(err)   // true
code := cerrors.GetCode(err)         // cerrors.NotFound
```

## Options

Pass options when you create a cloud, for a test with or without an SDK:

```go
cloud := cloudemu.NewAWS(config.WithRegion("eu-west-1"), config.WithClock(clock))
```

- `WithRegion` sets the region. Otherwise it's `us-east-1`.
- `WithAccountID` sets the AWS account or Azure subscription, `123456789012` by default.
- `WithProjectID` sets the GCP project, `mock-project` by default.
- `WithAzureSubscriptions(ids...)` and `WithGCPProjects(ids...)` add more of them.
- `WithClock` takes a clock you can [move](features.md#move-the-clock), so a test doesn't have to wait.
- `WithLatency(d)` makes every call take that long.
- `WithInterceptors(list...)` lets you [record, count or fail calls](features.md#watch-slow-down-or-break-your-calls-from-go).
- `WithEnforceAuth()` checks credentials, which nobody does otherwise. See [Auth](auth.md).

To run real databases, caches or functions, see [real engines](real-engines.md#from-go).

## Good to know

- Which operations exist is in the [coverage list](coverage/README.md). Any other gets the cloud's own "not implemented" error, so you notice.
- Azure Service Bus has no AMQP, which the `azservicebus` client needs for messages. Managing namespaces and queues with `armservicebus` works, and so does sending and receiving over the REST API.
- Azure Resource Graph understands `where`, `project`, `order by`, `limit` and `count`. A query with anything else, such as `join` or `extend`, is a 400 `InvalidQuery`. A resource whose service doesn't track its resource group shows up in the group `default`.
- Some lists come back as one page, whatever page size you ask for.
- [Services](services.md#what-isnt-real) says what differs from the real cloud, service by service.
