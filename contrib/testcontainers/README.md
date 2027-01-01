# CloudEmu in Testcontainers

Start CloudEmu in a container from a Go test, and stop it when the test is over. It uses [Testcontainers for Go](https://golang.testcontainers.org/), so you need Docker.

```bash
go get github.com/stackshy/cloudemu/contrib/testcontainers
```

```go
import (
    "context"
    "testing"

    cloudemu "github.com/stackshy/cloudemu/contrib/testcontainers"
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

The port is a free one, so ask for the address each time. For the other clouds there are `AzureEndpoint`, `GCPEndpoint`, `KubernetesEndpoint` and `OCIEndpoint`. OCI is off by default, so start the container with `testcontainers.WithCmd("serve", "--host", "0.0.0.0", "--providers", "aws,azure,gcp,oci")`. `WithCmd` replaces the whole command, so put `cloudemu.WithEnforceAuth` after it. `Seed` takes a `seed.Fixtures` or anything that becomes the [same JSON](../../docs/server.md#load-test-data).

`AzureEndpoint` and `KubernetesEndpoint` are `https`. Azure has a self-signed certificate: [how to trust it](../../docs/connect.md#the-azure-certificate). For Kubernetes, see [below](#kubernetes).

For a fixed version or an image of your own, pass `cloudemu.WithImage("...")` to `Run`.

## Kubernetes

Create a cluster in EKS, AKS or GKE first. Its endpoint has the port of the server inside the container, so take only the path, `/k8s/<id>`, and put `KubernetesEndpoint` in front. For AKS, the endpoint is the `server` in the kubeconfig. A GKE endpoint has no scheme, so put `https://` in front of it before you parse it. The certificate to trust comes with the cluster. With EKS and `client-go`:

```go
base, _ := ctr.KubernetesEndpoint(ctx)
u, _ := url.Parse(*cluster.Endpoint) // cluster is from DescribeCluster
ca, _ := base64.StdEncoding.DecodeString(*cluster.CertificateAuthority.Data)

client, err := kubernetes.NewForConfig(&rest.Config{
    Host: base + u.Path,
    // The certificate has this name, also when Docker runs on another machine.
    TLSClientConfig: rest.TLSClientConfig{CAData: ca, ServerName: "localhost"},
})
```

`Reset` deletes the clusters, and a new one comes with a new certificate.

## With credentials checked

`cloudemu.WithEnforceAuth(token)` starts the server with `--enforce-auth`. `Reset` and `Seed` send the token for you. If you pass `""`, it makes one up.

Your app then needs a real key, and a Kubernetes client needs a token. Seed the first user before you make a call:

```json
{ "iamUsers": [{ "name": "admin", "accessKeys": [
    { "accessKeyId": "AKIAADMIN00000000001", "secretAccessKey": "change-me" } ] }] }
```

An access key ID is `AKIA` and 16 capital letters or digits.

## Tests of this module

`go test ./...` in this directory builds the image from the `Dockerfile` of the repository. It needs Docker and fails without it.
