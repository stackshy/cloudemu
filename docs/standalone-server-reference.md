# Server reference

Details to look up. If you are new here, start with [The server](standalone-server.md).

## Every flag

`cloudemu start` takes these too. Where a variable is named, it sets the default and the flag wins.

### Clouds and addresses

| Flag | Default | What it does |
|---|---|---|
| `--providers` | `aws,azure,gcp` | the clouds to start: `aws`, `azure`, `gcp`, `oci` |
| `--host` | `127.0.0.1` | the address to listen on |
| `--advertise-host` | `--host`, or `127.0.0.1` when that is `0.0.0.0` | the address in the kubeconfig of a cluster and in its certificate |
| `--aws-port` | `4566` | |
| `--azure-port` | `4568` | |
| `--gcp-port` | `4569` | |
| `--k8s-port` | `4570` | an empty value turns Kubernetes off |
| `--oci-port` | `4571` | |
| `--gcp-grpc-port` | off | a port for Google clients that speak gRPC. Set their `BIGTABLE_EMULATOR_HOST` or `PUBSUB_EMULATOR_HOST` to it |
| `--endpoints-file` | | write the addresses to this file as JSON |

### Accounts and regions

| Flag | Default | What it does |
|---|---|---|
| `--region` | `us-east-1` | the region of calls that name none. With AWS running it has to be a real AWS region |
| `--account-id` | `000000000000` | the AWS account |
| `--azure-subscription` | `00000000-0000-0000-0000-000000000000` | a subscription that exists. Repeat it for more. The first one is CloudEmu's own. Calls to any other get 404 `SubscriptionNotFound` |
| `--project-id` | `cloudemu-local` | the GCP project that exists from the start. Seeds go there |
| `--gcp-project` | | one more GCP project that exists. Repeat it for more. Any other project has to be created first |
| `--oci-tenancy` | `ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy` | the OCI tenancy, which is also the root compartment. The Object Storage namespace comes from it |
| `--oci-kms-endpoint-domain` | | give each OCI vault its own host names, `<label>-management.<domain>` and `<label>-crypto.<domain>`. They have to resolve to CloudEmu. Variable: `CLOUDEMU_OCI_KMS_ENDPOINT_DOMAIN` |

### Certificates

These are for the Azure port.

| Flag | What it does |
|---|---|
| `--tls-cert`, `--tls-key` | use your own certificate. Give both |
| `--tls-host` | one more name or address in the generated certificate. Repeat it for more |
| `--azure-cert-file` | write the certificate to this file. `start` writes `~/.cloudemu/azure-cert.pem` |

### Saving state

[Persistence](persistence.md) explains these.

| Flag | Default | What it does |
|---|---|---|
| `--persist` | off | save the state and load it at the next start. Needs `--state-file`, which `start` fills in for you |
| `--state-file` | | the state file. The data is next to it, in `<state-file>.d` |
| `--persist-metadata-only` | off | don't save the contents of objects |
| `--persist-strategy` | `scheduled` | when to save: `scheduled`, `on-request`, `on-shutdown` or `manual`. Variable: `CLOUDEMU_PERSIST_STRATEGY` |
| `--persist-interval` | `15s` | how often `scheduled` saves. Variable: `CLOUDEMU_PERSIST_INTERVAL` |
| `--init-dir` | | load every `*.json` seed in this directory at start |
| `--shutdown-timeout` | `10s` | how long a stop waits for open requests. With `--persist`, up to 4 seconds of it are kept for the last save |

### Behavior

| Flag | Default | What it does |
|---|---|---|
| `--latency` | `0` | delay every request once, HTTP and gRPC. `/_cloudemu` is not delayed |
| `--async-settle` | off | new resources report `pending` or `creating` for a moment. Variable: `CLOUDEMU_ASYNC_SETTLE` |
| `--tick-interval` | `1s` | how often alarms and other timed work run. `0` turns it off. Variable: `CLOUDEMU_TICK_INTERVAL` |
| `--k8s-nodes` | `1` | nodes in each new cluster. With more than one, the first is a control plane that takes no normal Pods. Variable: `CLOUDEMU_K8S_NODES` |
| `--k8s-progression` | off | Pods start as Pending and go to Running step by step. Variable: `CLOUDEMU_K8S_PROGRESSION` |
| `--k8s-progression-interval` | `1s` | the time between those steps. Variable: `CLOUDEMU_K8S_PROGRESSION_INTERVAL` |
| `--vcr` | off | `record` the requests and answers, or `replay` them |
| `--vcr-cassette` | | the file to record to or replay from. Needed with `--vcr` |
| `--vcr-strict` | `true` | when replaying, answer 501 to a request that was not recorded. `false` lets CloudEmu serve it |

### Access and output

| Flag | Default | What it does |
|---|---|---|
| `--enforce-auth` | off | check the credentials of every request, and IAM policies on AWS. See [Auth](auth.md) |
| `--admin-token` | random | the token for `/_cloudemu` with `--enforce-auth`. Variable: `CLOUDEMU_ADMIN_TOKEN` |
| `--admin-token-file` | | write that token to a file and don't print it. Variable: `CLOUDEMU_ADMIN_TOKEN_FILE` |
| `--admin` | on | serve `/_cloudemu`. `--admin=false` turns it off, and with it `snapshot`, `net`, `cost`, `inject` and `chaos` |
| `--log-requests` | off | print every request |
| `--quiet` | off | don't print the addresses at start |

`cloudemu start` keeps its files in `~/.cloudemu`, so it sets `--endpoints-file`, `--state-file`, `--admin-token-file`, `--azure-cert-file` and `--quiet` itself and ignores yours.

## The `/_cloudemu` calls

They work on every port.

| Call | What it does |
|---|---|
| `POST reset` | empty all clouds |
| `POST seed` | load a fixture into the cloud of this port. At most 32 MiB |
| `GET health` | 200 with `{"status":"ok"}`. With `--persist` it is 503 while saving fails |
| `GET` and `POST snapshot` | download or replace the whole state |
| `POST snapshot/<name>`, `snapshot/<name>/rewind`, `snapshot/<from>/fork/<to>`, `DELETE snapshot/<name>` | save, go back to, copy and delete a named state |
| `inject`, `chaos` | see [Chaos](chaos.md#on-a-running-server) |
| `GET net/can-connect`, `net/trace` | see [Topology](topology.md) |
| `GET cost` | the cost estimate |
| `GET cognito/codes?userPoolId=<pool>&username=<name>` | the confirmation code Cognito would have sent |

A reset lets running requests finish. If one is still busy after 5 seconds, you get a 503 with `Retry-After: 1` and nothing has changed.

### What a seed can hold

`buckets`, `tables`, `secrets` and `instances` work in every cloud. The instance type has to be one that cloud knows. OCI, for example, has no `t3.micro`.

| Key | Port | Example |
|---|---|---|
| `iamUsers` | AWS | `[{"name":"admin","accessKeys":[{"accessKeyId":"AKIAADMIN00000000001","secretAccessKey":"change-me"}]}]` |
| `azureSubscriptions` | Azure | `["11111111-2222-3333-4444-555555555555"]` |
| `gcpProjects` | GCP | `["team-a"]` |

A key for one cloud needs a file of its own, because the other ports refuse it.

In an init directory, a file that is not valid JSON stops the start. A resource that already exists only prints a warning, so `--init-dir` and `--persist` go together.

From Go, the [`seed`](https://pkg.go.dev/github.com/stackshy/cloudemu/v2/seed) package loads the same files:

```go
//go:embed testdata/fixtures.json
var fixtures embed.FS

f, err := seed.LoadFS(fixtures, "testdata/fixtures.json")
applied, err := seed.Apply(ctx, f, seed.Target{Storage: cloud.S3, Database: cloud.DynamoDB})
```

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
