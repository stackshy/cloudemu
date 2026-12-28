# CloudEmu inside a Go test

In a Go test you don't need a separate server. Start CloudEmu in the test itself and point your real SDK client at it. The test needs no container and no fixed port, and every test can have a cloud of its own.

If your app is already running, or isn't written in Go, use [the server](standalone-server.md) instead.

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

## Good to know

- Which operations exist is in the [coverage list](coverage/README.md). Any other gets the cloud's own "not implemented" error, so you notice.
- Nobody checks your credentials, unless you create the cloud with `config.WithEnforceAuth()`. See [Auth](auth.md).
- Azure Service Bus has no AMQP, which the `azservicebus` client needs for messages. Managing namespaces and queues with `armservicebus` works, and so does sending and receiving over the REST API.
- Cosmos DB queries have no `JOIN`, no spatial functions and no user-defined functions.
- Azure Resource Graph answers a query with whole rows. It accepts `project`, `summarize` and `join`, and ignores them. A resource whose service doesn't track its resource group shows up in the group `default`.
- Some lists come back as one page, whatever page size you ask for.
- [Services](services.md) says what differs from the real cloud, service by service, and what a Kubernetes cluster can do.
