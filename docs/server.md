# The server

`cloudemu serve` runs your local cloud. It listens on one port per cloud, and any app, CLI or SDK can talk to it.

```
   AWS CLI, boto3, Terraform ----> :4566  AWS         +------------+
   az, Azure SDKs            ----> :4568  Azure       |            |
   Google SDKs               ----> :4569  GCP         |  cloudemu  |
   kubectl, client-go        ----> :4570  Kubernetes  |   serve    |
   OCI SDKs                  ----> :4571  OCI         +------------+
```

Azure and Kubernetes speak HTTPS, the others HTTP. OCI is off unless you start it with `--providers aws,azure,gcp,oci`.

## Install it

With Docker there is nothing to install:

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

In a checkout, `docker compose up` does the same. From a Go test suite, the [Testcontainers module](../contrib/testcontainers) starts and stops the container for you.

Without Docker, take the one you like and run `cloudemu serve`:

```sh
brew install stackshy/tap/cloudemu
pip install cloudemu
npm install --save-dev cloudemu          # then npx cloudemu serve
curl -fsSL https://raw.githubusercontent.com/stackshy/cloudemu/HEAD/install.sh | sh
go install github.com/stackshy/cloudemu/v2/cmd/cloudemu@latest
```

The script checks the download against its SHA-256. You can give it a version (`| sh -s -- v2.16.0`) or a directory (`| INSTALL_DIR="$HOME/bin" sh`). Binaries for every platform are on the [releases page](https://github.com/stackshy/cloudemu/releases).

`eval "$(cloudemu env)"` points the AWS CLI and SDKs in your terminal at the server. [Getting started](getting-started.md#3-connect-your-app) has the other clouds and the SDK code.

If a port is taken, `cloudemu doctor` tells you which one. It exits with an error then, so a CI job can run it. Move the port with `--aws-port` and its [siblings](#clouds-and-addresses).

This server keeps everything in memory and runs none of your code. The `:engines` image runs real databases, Redis, functions and containers. See [Real engines](real-engines.md).

## Run it in the background

On Linux and macOS:

```sh
cloudemu start       # prints the addresses and gives you your terminal back
cloudemu status
cloudemu logs -f
cloudemu stop
cloudemu delete      # stop, and remove the log and the saved state
```

`start` takes the same flags as `serve`. Its files are in `~/.cloudemu`. To use another place, add `--home <dir>` to each of these commands.

A few more commands talk to the server you started this way:

- `cloudemu snapshot save` and `load` keep a state and go back to it ([Persistence](persistence.md#save-points)).
- `cloudemu net can-connect` tells you why one machine can't reach another ([Features](features.md#can-a-reach-b)).
- `cloudemu inject` and `cloudemu chaos` make calls fail or slow ([Features](features.md#make-calls-fail)).
- `cloudemu cost` estimates what your setup would cost ([Features](features.md#what-would-this-cost)).

For a container, or a server you started with `serve`, there are [HTTP calls](#the-_cloudemu-calls) instead.

## Keep your data

`cloudemu start --persist` saves your resources every 15 seconds and loads them at the next start. [Persistence](persistence.md) explains it, also for `serve` and Docker.

## Reset between tests

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

This empties all clouds, whichever port you call.

## Load test data

Write it down once:

```json
{
  "buckets": [
    { "name": "app-data", "objects": [{ "key": "config.yaml", "body": "port: 8080" }] }
  ],
  "tables": [
    { "name": "users", "partitionKey": "id", "items": [{ "id": "u1", "name": "Ada" }] }
  ],
  "secrets": [{ "name": "db-password", "value": "s3cr3t" }],
  "instances": [{ "imageId": "ami-123", "instanceType": "t3.micro", "count": 2 }]
}
```

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/seed --data @fixtures.json
```

`seed` fills only the cloud whose port you call. The same file makes S3 buckets on 4566, Blob containers on 4568 and Cloud Storage buckets on 4569. The instance type has to be one that cloud knows. OCI, for example, has no `t3.micro`.

To load data at every start, put the files into `~/.cloudemu/init.d` and use `cloudemu start`, or name a directory with `cloudemu serve --init-dir ./fixtures`. The files are loaded into every cloud, in the order of their names. A file that is not valid JSON stops the start. A resource that already exists only prints a warning, so `--init-dir` and `--persist` go together.

Some keys belong to one cloud. Put them into a file of their own, because the other ports refuse it:

- `iamUsers` on the AWS port creates users with access keys ([example](auth.md#aws-try-a-policy)).
- `ocmOfflineTokens` on the AWS port takes tokens for `rosa login` ([ROSA](auth.md#rosa-in-detail)).
- `azureSubscriptions` on the Azure port takes a list of subscription IDs.
- `gcpProjects` on the GCP port takes a list of projects, such as `["team-a"]`.
- `ociUsers` on the OCI port creates users with API keys ([example](auth.md#oci-add-an-api-key)).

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

## Trust the Azure certificate

CloudEmu makes a new certificate for the Azure port at every start. On your own machine it is fine to skip the check:

- `curl`: add `-k`, as in `curl -k https://localhost:4568/...`
- Node.js: set `NODE_TLS_REJECT_UNAUTHORIZED=0`
- Python: `connection_verify=False` in the Azure SDK, `verify=False` in `requests`
- Go: `&tls.Config{InsecureSkipVerify: true}` in the HTTP transport
- .NET: `ServerCertificateCustomValidationCallback = (_, _, _, _) => true`

To check it properly, let CloudEmu write the certificate to a file with `--azure-cert-file azure.pem` and trust that file. You can also bring your own with `--tls-cert cert.pem --tls-key key.pem`. The certificate is for `localhost`, `127.0.0.1` and `::1`. Add other names with `--tls-host myhost.local`.

## Push Docker images to ECR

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

---

The rest of this page is for looking things up.

## Every flag

Without any flags you get AWS, Azure, GCP and Kubernetes on `127.0.0.1`, nothing saved and nobody asked for credentials. `cloudemu start` takes these flags too. Where a variable is named, it sets the default and the flag wins.

### Clouds and addresses

- `--providers` lists the clouds to start: `aws`, `azure`, `gcp`, `oci`. You get the first three if you don't say.
- `--host` is the address to listen on, normally `127.0.0.1`. `0.0.0.0` lets other machines in.
- `--advertise-host` is the address that goes into the kubeconfig of a cluster and into its certificate. Set it to use the cluster from another machine. It is the same as `--host`, or `127.0.0.1` when that is `0.0.0.0`.
- `--aws-port`, `--azure-port`, `--gcp-port`, `--k8s-port` and `--oci-port` move a port. An empty `--k8s-port` turns Kubernetes off.
- `--gcp-grpc-port` opens a port for Google clients that speak gRPC. Set their `BIGTABLE_EMULATOR_HOST` or `PUBSUB_EMULATOR_HOST` to it. With `--enforce-auth` they need a bearer token. It's off by default.
- `--endpoints-file cloudemu.json` writes the addresses to a file, for scripts that configure an app: `{"aws": "http://127.0.0.1:4566", "azure": "https://127.0.0.1:4568", ...}`.

### Accounts and regions

- `--region` is the region of calls that name none, `us-east-1` by default. With AWS running it has to be a real AWS region.
- `--account-id` is the AWS account, `000000000000` by default.
- `--azure-subscription` is a subscription that exists, `00000000-0000-0000-0000-000000000000` by default. Repeat it for more. The first one is CloudEmu's own. Calls to any other get 404 `SubscriptionNotFound`.
- `--project-id` is the GCP project that exists from the start, `cloudemu-local` by default. Seeds go there.
- `--gcp-project` adds one more GCP project. Repeat it for more. Any other project has to be created first.
- `--oci-tenancy` is the OCI tenancy, which is also the root compartment. The Object Storage namespace comes from it. The default is `ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy`.
- `--oci-kms-endpoint-domain` gives each OCI vault [its own host names](services.md#more-than-one-oci-vault). Variable: `CLOUDEMU_OCI_KMS_ENDPOINT_DOMAIN`.

### Certificates

These are for the [Azure port](#trust-the-azure-certificate).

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
- `--init-dir` loads every `*.json` [seed](#load-test-data) in a directory at the start.
- `--shutdown-timeout` is how long a stop waits for open requests, `10s` by default. With `--persist`, up to 4 seconds of it are kept for the last save.

### Behavior

- `--latency 20ms` delays every request once, HTTP and gRPC. `/_cloudemu` is not delayed.
- `--async-settle` lets new resources report `pending` or `creating` for a moment. Variable: `CLOUDEMU_ASYNC_SETTLE`.
- `--tick-interval` is how often alarms and other timed work run, every `1s` by default. `0` turns it off. Variable: `CLOUDEMU_TICK_INTERVAL`.
- `--k8s-nodes` is the number of nodes in each new cluster, `1` by default. With more, the first is a control plane that takes no normal Pods. Variable: `CLOUDEMU_K8S_NODES`.
- `--k8s-progression` lets Pods [start step by step](kubernetes.md#see-pods-start). Variable: `CLOUDEMU_K8S_PROGRESSION`.
- `--k8s-progression-interval` is the time between those steps, `1s` by default. Variable: `CLOUDEMU_K8S_PROGRESSION_INTERVAL`.
- `--vcr record` and `--vcr replay` [record and play back](features.md#record-and-replay) the answers. Both need `--vcr-cassette`, the file.
- `--vcr-strict=false` lets CloudEmu answer a request that isn't in the recording. Otherwise that gets a 501.

### Access and output

- `--enforce-auth` checks the credentials of every request, and IAM policies on AWS. See [Auth](auth.md).
- `--admin-token` is the token for `/_cloudemu` with `--enforce-auth`. Without it you get a random one. Variable: `CLOUDEMU_ADMIN_TOKEN`.
- `--admin-token-file` writes that token to a file and doesn't print it. Variable: `CLOUDEMU_ADMIN_TOKEN_FILE`.
- `--admin=false` turns `/_cloudemu` off, and with it `snapshot`, `net`, `cost`, `inject` and `chaos`.
- `--log-requests` prints every request.
- `--quiet` doesn't print the addresses at the start.

`cloudemu start` keeps its files in `~/.cloudemu`, so it sets `--endpoints-file`, `--state-file`, `--admin-token-file`, `--azure-cert-file` and `--quiet` itself and ignores yours.

`cloudemu doctor` looks whether the default ports are free and whether you have Docker, which only the `:engines` image needs. If you will listen on another address, tell it: `cloudemu doctor --host 0.0.0.0`.

## The `/_cloudemu` calls

They work on every port. With `--enforce-auth` all but `health` need the [admin token](auth.md#the-admin-token): `-H "Authorization: Bearer <token>"`.

- `POST reset` empties all clouds. It lets running requests finish. If one is still busy after 5 seconds, you get a 503 with `Retry-After: 1` and nothing has changed.
- `POST seed` loads test data of at most 32 MiB into the cloud of this port.
- `GET health` answers 200 with `{"status":"ok"}`. With `--persist` it turns to 503 while saving fails.
- `GET snapshot` downloads the whole state, and `POST snapshot` replaces it. The calls for save points with a name are in [Persistence](persistence.md#over-http).
- `GET cost` is the cost estimate, `GET net/can-connect` and `GET net/trace` answer [who reaches whom](features.md#can-a-reach-b).
- `inject` and `chaos` make calls [fail](features.md#make-calls-fail).
- `GET cognito/codes?userPoolId=<pool>&username=<name>` gives you the confirmation code Cognito would have sent.
