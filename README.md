<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/stackshy/cloudemu/development/.github/logo-dark.png" />
    <img src="https://raw.githubusercontent.com/stackshy/cloudemu/development/.github/logo-light.png" alt="cloudemu logo" width="440" />
  </picture>
</p>

<p align="center">A local emulator for the AWS, Azure, GCP, OCI and Kubernetes APIs. Run one container, point your app, SDK, CLI or Terraform at it.</p>

<p align="center">
  <a href="https://github.com/stackshy/cloudemu/pkgs/container/cloudemu"><img src="https://img.shields.io/badge/docker-ghcr.io%2Fstackshy%2Fcloudemu-2496ED?logo=docker&logoColor=white" alt="Docker Image"></a>
  <a href="https://pkg.go.dev/github.com/stackshy/cloudemu/v2"><img src="https://pkg.go.dev/badge/github.com/stackshy/cloudemu/v2.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/stackshy/cloudemu/v2"><img src="https://goreportcard.com/badge/github.com/stackshy/cloudemu/v2" alt="Go Report Card"></a>
  <a href="https://github.com/stackshy/cloudemu/blob/development/LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License"></a>
  <img src="https://img.shields.io/badge/providers-AWS_|_Azure_|_GCP_|_OCI_|_Kubernetes-orange" alt="Providers">
</p>

<p align="center">
  <a href="https://zop.dev/zopday/app/deploy?image=ghcr.io/stackshy/cloudemu:latest&amp;port=8000"><img src="https://zop.dev/deploytozopday-inkhard.svg" alt="Deploy to Zopday"></a>
</p>

---

cloudemu is a local cloud for development. It serves the AWS, Azure, GCP, OCI and Kubernetes APIs from memory, in one process. You run it once (`docker run` or `cloudemu serve`), point your normal SDK, CLI or Terraform (any language) at its endpoint, and your app runs unchanged. You don't need a cloud account or network access, and nothing is billed. State is deterministic and can be reset at any time.

It emulates the API surface your code calls. It does not create real infrastructure.

Coming from LocalStack? cloudemu serves AWS on the same port, 4566, and also covers Azure, GCP, OCI and Kubernetes.

> **For AI agents and integrators.** Using cloudemu in an app means running it as a server and changing only configuration:
> 1. Start it with `docker run -p 4566-4570:4566-4570 ghcr.io/stackshy/cloudemu:latest` (or `cloudemu serve`). AWS is on 4566, Azure 4568, GCP 4569 and Kubernetes 4570. OCI is opt-in:
>    ```sh
>    docker run -p 4566-4571:4566-4571 ghcr.io/stackshy/cloudemu:latest serve --host 0.0.0.0 --providers aws,azure,gcp,oci
>    ```
> 2. Point the app's existing SDK clients at it through config or env vars, for example `AWS_ENDPOINT_URL=http://127.0.0.1:4566` with dummy credentials (`AWS_ACCESS_KEY_ID=test`, `AWS_SECRET_ACCESS_KEY=test`). In production the same variables are unset or point at the real cloud, so the code path does not change.
> 3. For S3, use `127.0.0.1` in the endpoint, or turn on path-style addressing (Go `UsePathStyle`, JS `forcePathStyle`; boto3 already does this). With a hostname such as `localhost` or a compose service name, the Go and JS SDKs put the bucket in the hostname (`bucket.localhost`), which does not resolve.
> 4. Run the app the way it normally runs (`go run`, `npm start`, `docker compose up`, Terraform).
>
> Do not add a `_test.go` file, import the cloudemu Go module, or mock clients to integrate an app. The Go library mode below is only for Go unit tests written inside code that already imports cloudemu. A runnable example is in [examples/local-dev](examples/local-dev).

## Ways to run it

1. Standalone server or Docker: `cloudemu serve` or `docker run … ghcr.io/stackshy/cloudemu`. A long-running local cloud that any app, CLI or SDK can use, similar to LocalStack.
2. In-process SDK server (Go): an `httptest.NewServer` that your tests point the real SDKs at. No container needed.
3. Typed Go API: call the in-memory backends directly, e.g. `cloud.EC2.RunInstances(ctx, …)`.

## Install

```sh
# Homebrew (macOS / Linux)
brew install stackshy/tap/cloudemu

# Install script (macOS / Linux). Downloads the release binary and checks its SHA-256.
curl -fsSL https://raw.githubusercontent.com/stackshy/cloudemu/HEAD/install.sh | sh

# Go toolchain
go install github.com/stackshy/cloudemu/v2/cmd/cloudemu@latest

# Docker (nothing to install, runs the server)
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 \
  ghcr.io/stackshy/cloudemu:latest
```

Prebuilt binaries are on the [releases page](https://github.com/stackshy/cloudemu/releases). The install script takes a version argument (`... | sh -s -- v2.5.0`) and an `INSTALL_DIR` override (`... | INSTALL_DIR="$HOME/bin" sh`). To use cloudemu as a Go library, see [Library mode](#library-mode-optional-go-unit-tests-only) below.

## Quickstart

To use cloudemu with an existing application, run it as a server and change your SDK's endpoint (`AWS_ENDPOINT_URL` / `BaseEndpoint`, `option.WithEndpoint`, or the Azure ARM endpoint override). You don't need a `_test.go` file for this. The in-process library mode shown further down is for Go unit tests.

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 \
  ghcr.io/stackshy/cloudemu:latest
#   AWS 4566 · Azure 4568 (TLS) · GCP 4569 · Kubernetes 4570 (TLS)
# Apple Silicon: add --platform linux/amd64 if the amd64 image won't start natively.
```

Any SDK or CLI works against it:

```sh
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
aws --endpoint-url http://127.0.0.1:4566 s3 mb s3://demo
aws --endpoint-url http://127.0.0.1:4566 s3 ls
```

In code, you build the client the same way as in production and only change the endpoint:

```go
// AWS (aws-sdk-go-v2), or export AWS_ENDPOINT_URL=http://127.0.0.1:4566
client := s3.NewFromConfig(cfg, func(o *s3.Options) {
    o.BaseEndpoint = aws.String("http://127.0.0.1:4566")
    o.UsePathStyle = true
})

// GCP (cloud.google.com/go)
gcs, _ := storage.NewClient(ctx,
    option.WithEndpoint("http://127.0.0.1:4569"),
    option.WithoutAuthentication())

// Azure (azure-sdk-for-go): ARM endpoint override (HTTPS, self-signed cert)
cloudCfg := cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
    cloud.ResourceManager: {Endpoint: "https://127.0.0.1:4568", Audience: "https://management.azure.com"},
}}
```

The app then writes an object and reads it back from the in-memory backend:

```go
_, _ = client.PutObject(ctx, &s3.PutObjectInput{
    Bucket: aws.String("demo"), Key: aws.String("hello.txt"),
    Body: strings.NewReader("hi from my app")})

out, _ := client.GetObject(ctx, &s3.GetObjectInput{
    Bucket: aws.String("demo"), Key: aws.String("hello.txt")})
// out.Body streams "hi from my app"
```

`kubectl apply -f deployment.yaml` works against the in-memory cluster. `curl -X POST http://127.0.0.1:4566/_cloudemu/reset` clears all state between tests. Flags and per-SDK setup are in [docs/standalone-server.md](docs/standalone-server.md).

### Library mode (optional, Go unit tests only)

If you are writing Go unit tests inside code that already imports cloudemu, you can skip the server and run it in-process. To integrate an existing app, use the server mode above instead.

```go
cloud := cloudemu.NewAWS()
ts := httptest.NewServer(awsserver.NewFromProvider(cloud))
defer ts.Close()

cfg, _ := config.LoadDefaultConfig(ctx) // credentials/region are ignored
client := s3.NewFromConfig(cfg, func(o *s3.Options) {
    o.BaseEndpoint = aws.String(ts.URL)
    o.UsePathStyle = true
})
client.PutObject(ctx, &s3.PutObjectInput{ /* … */ }) // hits the in-memory backend
```

`go get github.com/stackshy/cloudemu/v2` (Go 1.25+). See [docs/getting-started.md](docs/getting-started.md).

## Coverage

77 AWS, 78 Azure, 57 GCP and 10 OCI services (179 service interfaces, 4,200+ operations), plus an in-memory Kubernetes data plane. The full list is generated from the code and lives in [docs/coverage](docs/coverage/README.md). Some of what's there:

- Storage, compute, databases: S3/Blob/GCS, EC2/VMs/GCE, DynamoDB/Cosmos/Firestore, RDS/Aurora, Cloud SQL, Spanner, Bigtable
- Serverless and containers: Lambda/Functions, App Runner, Cloud Run, ECS, Container Apps, and EKS/AKS/GKE with a Kubernetes API
- Messaging and events: SQS/SNS/EventBridge, Service Bus/Event Grid/Event Hubs, Pub/Sub/Eventarc
- Networking, DNS, load balancing: VPC, security groups, route tables, Global Accelerator, Azure Firewall, Route 53/Cloud DNS, ELB
- Data and analytics: Athena, Glue, EMR, Kinesis, Synapse, Kusto, BigQuery, Dataproc
- Secrets, IAM, KMS, monitoring, logging: Secrets Manager/Key Vault, KMS, managed identities, CloudWatch/Azure Monitor, structured logs
- AI/ML: Bedrock, SageMaker, Vertex AI, Azure OpenAI
- Governance and FinOps: Backup, Config, Chaos Studio, management locks, Cost Explorer / Cost Management / Cloud Billing

The Kubernetes data plane supports CRUD, server-side apply and watch streams, so `client-go` informers work. Controllers converge synchronously: writing a Deployment brings its Pods to Running. It has a scheduler (node and inter-pod affinity, topology spread, scoring), an optional multi-node cluster (`--k8s-nodes N`, taints/tolerations, adding and removing nodes at runtime), and `exec`/`attach` over WebSocket. See [docs/services.md](docs/services.md).

## Tooling

- Terraform / OpenTofu: `apply`, `plan` and `destroy` run against cloudemu, and CI checks that a second apply is a no-op. The [`cloudemu-tf`](contrib/terraform) wrapper handles the provider setup. See [docs/terraform.md](docs/terraform.md).
- Testcontainers (Go): starts and stops cloudemu from your test suite. See [contrib/testcontainers](contrib/testcontainers).
- Any SDK or CLI in any language, since cloudemu speaks the real wire protocols.

## Features

| Feature | What you get | How |
|---|---|---|
| **Service integrations** | S3 notifications, SNS fan-out, EventBridge rules, Lambda event sources, Step Functions, API Gateway to Lambda, CloudFormation stacks, CloudWatch alarms, Event Grid and Pub/Sub push deliver across services | Always on. [docs/service-integrations.md](docs/service-integrations.md) |
| **Auth and IAM** | SigV4 verification and IAM policy authorization for every AWS call (explicit deny wins); bearer-token checks for Azure | `--enforce-auth`. [docs/auth.md](docs/auth.md) |
| **Real engines** | Your Lambda and Functions code runs; Redis, Postgres and MySQL serve real clients; ECS and Cloud Run run real containers | `ghcr.io/stackshy/cloudemu:engines`. [docs/real-engines.md](docs/real-engines.md) |
| **Persistence** | Save, restore, rewind and fork the whole emulator's state, with IDs kept | `--persist`, `cloudemu snapshot`. [docs/persistence.md](docs/persistence.md) |
| **Seeding and reset** | Load buckets, tables, secrets, instances and IAM users from JSON; wipe state between tests | `--init-dir`, `/_cloudemu/seed`, `/_cloudemu/reset` |
| **Record and replay** | Record wire traffic to a cassette and replay it with no backend | `--vcr record\|replay` |
| **Realistic timing** | Added latency on every call; resources pass through `CREATING` before `ACTIVE` | `--latency`, `--async-settle` |
| **Audit trails** | CloudTrail, Azure Activity Log and GCP audit logs record your API calls | Always on |
| **Regions** | AWS regions are isolated; global services (IAM, Route 53, CloudFront) are shared | Always on |
| **Network checks** | "Can A reach B, and why" from your VPCs, subnets and security groups | `cloudemu net`. [docs/topology.md](docs/topology.md) |
| **Cost estimate** | Price the resources you have created | `cloudemu cost` |
| **Background daemon** | Run in the background and point every CLI and SDK at it in one line | `cloudemu start`, `eval "$(cloudemu env)"` |
| **Go testing tools** | Fault injection, rate limiting, a fake clock and a call recorder (library mode only) | [docs/chaos.md](docs/chaos.md), [docs/features.md](docs/features.md) |

## Limitations

- State is in memory by default and is lost on exit unless you turn on persistence.
- Auth is off by default. With `--enforce-auth`, GCP, OCI and Kubernetes are still not checked, and Azure RBAC is not enforced.
- Schedulers (EventBridge Scheduler, Cloud Scheduler, Cloud Tasks) store schedules but never fire them.
- SNS HTTP and email subscriptions are accepted but nothing is sent. Secrets Manager rotation does not call a rotation Lambda.
- Fault injection and the fake clock are available in Go library mode only.
- There is no web UI.

## Docs

- [Getting Started](docs/getting-started.md): a working test in a few minutes
- [Standalone Server](docs/standalone-server.md): Docker, flags, ports
- [Terraform / OpenTofu](docs/terraform.md)
- [Persistence](docs/persistence.md): snapshot and restore emulator state
- [Service integrations](docs/service-integrations.md) · [Auth and IAM](docs/auth.md) · [Real engines](docs/real-engines.md)
- [Architecture](docs/architecture.md) · [Features](docs/features.md) · [Chaos](docs/chaos.md) · [Topology](docs/topology.md)
- [Capability coverage](docs/coverage/README.md): every service and operation, generated from the code

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the dev setup and the branch-from-`development` flow, and the [Code of Conduct](CODE_OF_CONDUCT.md). Report bugs or ask questions in [GitHub issues](https://github.com/stackshy/cloudemu/issues). For security issues, follow [SECURITY.md](SECURITY.md).

Thanks to everyone who has contributed code, docs and bug reports:

<a href="https://github.com/stackshy/cloudemu/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=stackshy/cloudemu" alt="cloudemu contributors" />
</a>

## Contact

For workshops, talks, partnerships or anything that doesn't fit an issue, email [connect@cloudemu.info](mailto:connect@cloudemu.info).

## Sponsor

cloudemu is free and MIT licensed, and it will stay that way. If it saves your team a cloud bill, a flaky CI run or an afternoon of setup, you can [sponsor the project](https://github.com/sponsors/NitinKumar004). It pays for the time spent fixing the gaps people hit and keeping up with new cloud features.

Thank you to our sponsors:

<a href="https://github.com/sponsors/NitinKumar004">
  <img src="https://img.shields.io/github/sponsors/NitinKumar004?label=Sponsors&logo=githubsponsors&color=EA4AAA" alt="cloudemu sponsors" />
</a>

## License

MIT
