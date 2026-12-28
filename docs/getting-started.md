# Getting started

In five minutes you have a cloud on your laptop and your app is talking to it.

## 1. Start it

```bash
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

If the image does not start on Apple Silicon, add `--platform linux/amd64`. No Docker? [Install the binary](standalone-server.md#install--run) and run `cloudemu serve`.

It prints one address per cloud. AWS is on `http://127.0.0.1:4566`.

## 2. Try it

Open a second terminal. Any key and secret will do:

```bash
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1

aws s3 mb s3://demo
echo "hello" | aws s3 cp - s3://demo/hello.txt
aws s3 cp s3://demo/hello.txt -
```

The last command prints `hello`. The bucket never left your laptop.

## 3. Run your app

Start your app from the same terminal, as you always do. A current AWS SDK reads `AWS_ENDPOINT_URL` by itself, so there is nothing to change in the code.

For Azure, Google Cloud and older AWS SDKs you set the address where your app creates its client. [Connect your app](integration.md) shows how.

## 4. Start over

```bash
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

Everything you created is gone, in every cloud. Tests often do this before they start.

## Without a server, from Go

Go code can also use CloudEmu as a library. There is no port and no container, which is handy for unit tests. You need Go 1.25 or later:

```bash
go get github.com/stackshy/cloudemu/v2
```

```go
package main

import (
    "context"
    "fmt"

    "github.com/stackshy/cloudemu/v2"
)

func main() {
    ctx := context.Background()
    cloud := cloudemu.NewAWS()

    if err := cloud.S3.CreateBucket(ctx, "photos"); err != nil {
        panic(err)
    }

    err := cloud.S3.PutObject(ctx, "photos", "hello.txt", []byte("Hello!"), "text/plain", nil)
    if err != nil {
        panic(err)
    }

    obj, err := cloud.S3.GetObject(ctx, "photos", "hello.txt")
    if err != nil {
        panic(err)
    }

    fmt.Printf("%s (%d bytes)\n", obj.Data, obj.Info.Size) // Hello! (6 bytes)
}
```

`NewAzure`, `NewGCP` and `NewOCI` make the other clouds. Each one is a struct with a field per service, such as `cloud.EC2`, `cloud.DynamoDB` or `gcp.PubSub`, and your editor lists them all. The same kind of service has the same methods in every cloud: `CreateBucket` works on `aws.S3`, `azure.BlobStorage` and `gcp.GCS`.

If your code uses a real SDK, you don't have to rewrite it for this. Put a small HTTP server in front and point the SDK at it: see [SDK server](sdk-server.md).

### A machine and a table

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

### Errors

Every cloud returns the same error codes, so you can check them without knowing which cloud it was:

```go
import cerrors "github.com/stackshy/cloudemu/v2/errors"

_, err := cloud.S3.GetObject(ctx, "no-such-bucket", "key")
if cerrors.IsNotFound(err) {
    // ...
}

if cerrors.GetCode(err) == cerrors.PermissionDenied {
    // ...
}
```

### Options

Pass options when you create a cloud. A fake clock is the most useful one in tests, because time stands still until you move it:

```go
clock := config.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))

cloud := cloudemu.NewAWS(
    config.WithRegion("eu-west-1"),
    config.WithClock(clock),
)

clock.Advance(time.Hour)
```

| Option | Without it |
|---|---|
| `WithClock(clock)` | the real time |
| `WithRegion(region)` | `us-east-1` |
| `WithAccountID(id)`, the AWS account or Azure subscription | `123456789012` |
| `WithAzureSubscriptions(ids...)`, more subscriptions that exist | none |
| `WithProjectID(id)`, the GCP project | `mock-project` |
| `WithGCPProjects(ids...)`, more projects that exist | none |
| `WithLatency(d)`, a delay on every call | no delay |
| `WithInterceptors(list...)`, to [record, count or fail calls](features.md) | none |

To run real databases, caches or functions behind the library, see [real engines](real-engines.md#from-go).

## Where next

- [Connect your app](integration.md): the endpoint in each SDK
- [The server](standalone-server.md): run it in the background, load test data, save the state
- [Terraform](terraform.md)
- [What is covered](coverage/README.md): every service and operation
