# CloudEmu in Testcontainers

Start CloudEmu in a container from a Go test, and stop it when the test is over. It uses [Testcontainers for Go](https://golang.testcontainers.org/), so you need Docker.

```bash
go get github.com/stackshy/cloudemu/v2/contrib/testcontainers
```

```go
import (
    "context"
    "testing"

    cloudemu "github.com/stackshy/cloudemu/v2/contrib/testcontainers"
)

func TestMyApp(t *testing.T) {
    ctx := context.Background()

    ctr, err := cloudemu.Run(ctx) // pulls ghcr.io/stackshy/cloudemu:latest
    if err != nil {
        t.Fatal(err)
    }
    defer ctr.Terminate(ctx)

    endpoint, _ := ctr.AWSEndpoint(ctx)
    // give endpoint to the AWS SDK as its BaseEndpoint, then run your code

    ctr.Reset(ctx)            // empty it between tests
    ctr.Seed(ctx, myFixtures) // or load test data
}
```

The port is a free one, so ask for the address each time. For the other clouds there are `AzureEndpoint`, `GCPEndpoint` and `KubernetesEndpoint`. `Seed` takes a `seed.Fixtures` or anything that becomes the [same JSON](../../docs/standalone-server-reference.md#what-a-seed-can-hold).

For a fixed version or an image of your own, pass `cloudemu.WithImage("...")` to `Run`.

## With credentials checked

`cloudemu.WithEnforceAuth(token)` starts the server with `--enforce-auth`. `Reset` and `Seed` send the token for you. If you pass `""`, it makes one up.

Your app then needs a real key. Seed the first user before you make a call:

```json
{ "iamUsers": [{ "name": "admin", "accessKeys": [
    { "accessKeyId": "AKIAADMIN00000000001", "secretAccessKey": "change-me" } ] }] }
```

An access key ID is `AKIA` and 16 capital letters or digits.

## Tests of this module

`go test ./...` in this directory builds the image from the `Dockerfile` of the repository. It needs Docker and fails without it.
