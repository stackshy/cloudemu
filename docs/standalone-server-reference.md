# Server reference

Details to look up. If you are new here, start with [The server](standalone-server.md).

## Every flag

`cloudemu start` takes these too. Where a variable is named, it sets the default and the flag wins.

### Clouds and addresses

- `--providers` lists the clouds to start: `aws`, `azure`, `gcp`, `oci`. You get the first three if you don't say.
- `--host` is the address to listen on, normally `127.0.0.1`.
- `--advertise-host` is the address that goes into the kubeconfig of a cluster and into its certificate. It is the same as `--host`, or `127.0.0.1` when that is `0.0.0.0`.
- `--aws-port`, `--azure-port`, `--gcp-port`, `--k8s-port` and `--oci-port` move a port. They start at `4566`, `4568`, `4569`, `4570` and `4571`. An empty `--k8s-port` turns Kubernetes off.
- `--gcp-grpc-port` opens a port for Google clients that speak gRPC. Set their `BIGTABLE_EMULATOR_HOST` or `PUBSUB_EMULATOR_HOST` to it. With `--enforce-auth` they need a bearer token. It's off by default.
- `--endpoints-file` writes the addresses to a file, [as JSON](#the-addresses-as-json).

### Accounts and regions

- `--region` is the region of calls that name none, `us-east-1` by default. With AWS running it has to be a real AWS region.
- `--account-id` is the AWS account, `000000000000` by default.
- `--azure-subscription` is a subscription that exists, `00000000-0000-0000-0000-000000000000` by default. Repeat it for more. The first one is CloudEmu's own. Calls to any other get 404 `SubscriptionNotFound`.
- `--project-id` is the GCP project that exists from the start, `cloudemu-local` by default. Seeds go there.
- `--gcp-project` adds one more GCP project. Repeat it for more. Any other project has to be created first.
- `--oci-tenancy` is the OCI tenancy, which is also the root compartment. The Object Storage namespace comes from it. The default is `ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy`.
- `--oci-kms-endpoint-domain` gives each OCI vault its own host names, `<label>-management.<domain>` and `<label>-crypto.<domain>`. They have to resolve to CloudEmu. Variable: `CLOUDEMU_OCI_KMS_ENDPOINT_DOMAIN`.

### Certificates

These are for the Azure port.

- `--tls-cert` and `--tls-key` use your own certificate. Give both.
- `--tls-host` adds a name or address to the generated certificate. Repeat it for more.
- `--azure-cert-file` writes the certificate to a file. `start` writes `~/.cloudemu/azure-cert.pem`.

### Saving state

[Persistence](persistence.md) explains these.

- `--persist` saves the state and loads it at the next start. It needs `--state-file`, which `start` fills in for you.
- `--state-file` names the file. The data is next to it, in `<state-file>.d`.
- `--persist-metadata-only` leaves out the contents of objects.
- `--persist-strategy` says when to save: `scheduled` (the default), `on-request`, `on-shutdown` or `manual`. Variable: `CLOUDEMU_PERSIST_STRATEGY`.
- `--persist-interval` says how often `scheduled` saves, every `15s` by default. Variable: `CLOUDEMU_PERSIST_INTERVAL`.
- `--init-dir` loads every `*.json` seed in a directory at the start.
- `--shutdown-timeout` is how long a stop waits for open requests, `10s` by default. With `--persist`, up to 4 seconds of it are kept for the last save.

### Behavior

- `--latency 20ms` delays every request once, HTTP and gRPC. `/_cloudemu` is not delayed.
- `--async-settle` lets new resources report `pending` or `creating` for a moment. Variable: `CLOUDEMU_ASYNC_SETTLE`.
- `--tick-interval` is how often alarms and other timed work run, every `1s` by default. `0` turns it off. Variable: `CLOUDEMU_TICK_INTERVAL`.
- `--k8s-nodes` is the number of nodes in each new cluster, `1` by default. With more, the first is a control plane that takes no normal Pods. Variable: `CLOUDEMU_K8S_NODES`.
- `--k8s-progression` lets Pods start as Pending and go to Running step by step. Variable: `CLOUDEMU_K8S_PROGRESSION`.
- `--k8s-progression-interval` is the time between those steps, `1s` by default. Variable: `CLOUDEMU_K8S_PROGRESSION_INTERVAL`.
- `--vcr record` writes down requests and answers, and `--vcr replay` plays them back. Both need `--vcr-cassette`, the file.
- `--vcr-strict=false` lets CloudEmu answer a request that isn't in the recording. Otherwise that gets a 501.

### Access and output

- `--enforce-auth` checks the credentials of every request, and IAM policies on AWS. See [Auth](auth.md).
- `--admin-token` is the token for `/_cloudemu` with `--enforce-auth`. Without it you get a random one. Variable: `CLOUDEMU_ADMIN_TOKEN`.
- `--admin-token-file` writes that token to a file and doesn't print it. Variable: `CLOUDEMU_ADMIN_TOKEN_FILE`.
- `--admin=false` turns `/_cloudemu` off, and with it `snapshot`, `net`, `cost`, `inject` and `chaos`.
- `--log-requests` prints every request.
- `--quiet` doesn't print the addresses at the start.

`cloudemu start` keeps its files in `~/.cloudemu`, so it sets `--endpoints-file`, `--state-file`, `--admin-token-file`, `--azure-cert-file` and `--quiet` itself and ignores yours.

## The `/_cloudemu` calls

They work on every port.

**Reset and seed.** `POST reset` empties all clouds. `POST seed` loads a fixture of at most 32 MiB into the cloud of this port.

**Health.** `GET health` answers 200 with `{"status":"ok"}`. With `--persist` it turns to 503 while saving fails.

**States.** `GET snapshot` downloads the whole state, and `POST snapshot` replaces it. You can also keep states by name:

- `POST snapshot/<name>` saves one
- `POST snapshot/<name>/rewind` goes back to it
- `POST snapshot/<from>/fork/<to>` copies it
- `DELETE snapshot/<name>` deletes it

**Questions.** `GET cost` is the cost estimate. `GET net/can-connect` and `GET net/trace` are on the [Topology](topology.md) page.

**Failures.** `inject` and `chaos` are on the [Chaos](chaos.md#on-a-running-server) page.

**Cognito codes.** `GET cognito/codes?userPoolId=<pool>&username=<name>` gives you the confirmation code Cognito would have sent.

A reset lets running requests finish. If one is still busy after 5 seconds, you get a 503 with `Retry-After: 1` and nothing has changed.

### What a seed can hold

`buckets`, `tables`, `secrets` and `instances` work in every cloud. The instance type has to be one that cloud knows. OCI, for example, has no `t3.micro`.

Three more keys belong to one cloud each. On the AWS port, `iamUsers` creates users with their access keys:

```json
{ "iamUsers": [{ "name": "admin", "accessKeys": [
    { "accessKeyId": "AKIAADMIN00000000001", "secretAccessKey": "change-me" } ] }] }
```

On the Azure port, `azureSubscriptions` takes a list of subscription IDs, such as `["11111111-2222-3333-4444-555555555555"]`. On the GCP port, `gcpProjects` takes a list of projects, such as `["team-a"]`. On the AWS port, `ocmOfflineTokens` takes tokens for `rosa login` ([ROSA](auth.md#rosa-in-detail)).

A key for one cloud needs a file of its own, because the other ports refuse it.

In an init directory, a file that is not valid JSON stops the start. A resource that already exists only prints a warning, so `--init-dir` and `--persist` go together.

From Go, the [`seed`](https://pkg.go.dev/github.com/stackshy/cloudemu/v2/seed) package loads the same files:

```go
//go:embed testdata/fixtures.json
var fixtures embed.FS

f, err := seed.LoadFS(fixtures, "testdata/fixtures.json")
err = seed.Apply(ctx, f, seed.Target{
    Storage: cloud.S3, Database: cloud.DynamoDB,
    Secrets: cloud.SecretsManager, Compute: cloud.EC2,
})
```

Name a service for everything in the file. If one is missing, `Apply` returns an error and creates nothing.

## The addresses as JSON

`--endpoints-file cloudemu.json` writes this, for scripts that configure an app:

```json
{
  "aws": "http://127.0.0.1:4566",
  "azure": "https://127.0.0.1:4568",
  "gcp": "http://127.0.0.1:4569",
  "kubernetes": "https://127.0.0.1:4570"
}
```

## Check the ports first

`cloudemu doctor` looks whether the default ports are free and whether you have Docker, which only the `:engines` image needs. It exits with an error when a port of AWS, Azure, GCP or Kubernetes is taken, so a CI job can run it. If you will listen on another address, tell it: `cloudemu doctor --host 0.0.0.0`.

## Docker images in ECR

You can push images to the AWS port and pull them again. Docker trusts `localhost` without TLS, so there is nothing to configure:

```bash
aws ecr create-repository --repository-name app --region us-east-1
aws ecr get-login-password --region us-east-1 | docker login -u AWS --password-stdin localhost:4566
docker tag my-image localhost:4566/app:v1
docker push localhost:4566/app:v1
docker pull localhost:4566/app:v1
```

Create the repository first, as on AWS. A push to `localhost` goes to the default region of CloudEmu. A push to `<account>.dkr.ecr.<region>.amazonaws.com` goes to that region, if you make the name resolve to CloudEmu and list it in Docker's `insecure-registries`.

- `crane`, `oras` and buildx work too, with multi-arch images.
- To mount a layer from another repository, turn it on as on AWS: `aws ecr put-account-setting --name BLOB_MOUNTING --value ENABLED`. Otherwise Docker uploads it again.
- Layers are in memory. An upload nobody finishes is dropped after 7 days.
- On `localhost`, a repository can't be called `apis` or `email`, or start with `apis/` or `email/`. API Gateway and SES use those paths.
- With `--enforce-auth`, Docker's login is refused with a 401.
- The referrers API is missing. Clients then use the referrers tag, as with any older registry.

## What the cost estimate counts

`cloudemu cost` prices machines and database instances by type, Kubernetes control planes, unused public IPs, disks by type and size, and stored objects by size and storage class. Load balancers and NAT gateways have flat rates. A month has 730 hours, and prices differ per region. OCI machines are priced by OCPU and memory.

The prices are typical on-demand prices built into CloudEmu, good to about two digits. It does not count requests, data transfer, NoSQL throughput or free tiers. `--json` prints every resource with its price.
