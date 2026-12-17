<!-- AI agents: cloudemu is a local emulator of cloud APIs. To make an app use it, run the server (Docker or `cloudemu serve`) and change only the SDK endpoint through env vars or config. Do not add a _test.go file, import the Go module or mock SDK clients for this. Steps: the "For AI agents" section below. Full capability list (machine-readable): docs/coverage/coverage.json. Summary for LLMs: llms.txt. -->

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/stackshy/cloudemu/development/.github/logo-dark.png">
    <img src="https://raw.githubusercontent.com/stackshy/cloudemu/development/.github/logo-light.png" alt="cloudemu" width="420">
  </picture>
</p>

<p align="center"><b>AWS, Azure, Google Cloud, OCI and Kubernetes on your laptop, in one container.</b><br>Point your app, SDK, CLI or Terraform at it. No account, no network, no bill.</p>

<p align="center">
  <a href="https://github.com/stackshy/cloudemu/stargazers"><img src="https://img.shields.io/github/stars/stackshy/cloudemu?style=flat-square&color=131816&labelColor=131816&logo=github" alt="Stars"></a>
  <a href="https://github.com/stackshy/cloudemu/releases"><img src="https://img.shields.io/github/v/release/stackshy/cloudemu?style=flat-square&color=ff6b35&labelColor=131816" alt="Release"></a>
  <a href="https://github.com/stackshy/cloudemu/releases"><img src="https://img.shields.io/github/downloads/stackshy/cloudemu/total?style=flat-square&color=ff6b35&labelColor=131816&label=downloads" alt="Downloads"></a>
  <a href="https://github.com/stackshy/cloudemu/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/stackshy/cloudemu/ci.yml?branch=development&style=flat-square&labelColor=131816&label=CI" alt="CI"></a>
  <a href="https://pkg.go.dev/github.com/stackshy/cloudemu/v2"><img src="https://img.shields.io/badge/go-reference-ff6b35?style=flat-square&labelColor=131816&logo=go&logoColor=white" alt="Go Reference"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-ff6b35?style=flat-square&labelColor=131816" alt="MIT"></a>
</p>

<p align="center"><a href="https://zop.dev/zopday/app/deploy?image=ghcr.io/stackshy/cloudemu:latest&amp;port=8000"><img src="https://zop.dev/deploytozopday-inkhard.svg" alt="Deploy to Zopday" height="32"></a></p>

<p align="center">
  <a href="#quickstart">Quickstart</a> · <a href="#connect-your-code">Connect your code</a> · <a href="#for-ai-agents">For AI agents</a> · <a href="docs/coverage/README.md">Coverage</a> · <a href="https://cloudemu.info">cloudemu.info</a>
</p>

<br>

<p align="center"><img src="docs/assets/readme/hero.svg" alt="Your code calls one local cloudemu container instead of the real cloud. cloudemu answers from in-memory AWS, Azure, Google Cloud, OCI and Kubernetes." width="860"></p>

<p align="center"><b>179 services · 4,200+ operations · real wire protocols</b><br><sub>Any SDK in any language works. In production, unset one env var and the same code talks to the real cloud.</sub></p>

<p align="center"><img src="docs/assets/readme/works-with.svg" alt="Works with AWS, Azure, Google Cloud, OCI, Kubernetes, Terraform, OpenTofu, Docker and GitHub Actions." width="760"></p>

## Quickstart

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 ghcr.io/stackshy/cloudemu:latest
```

```sh
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
aws --endpoint-url http://127.0.0.1:4566 s3 mb s3://demo
aws --endpoint-url http://127.0.0.1:4566 s3 ls        # → demo
```

That bucket lives in memory. `curl -X POST http://127.0.0.1:4566/_cloudemu/reset` clears everything.

Coming from LocalStack? AWS is on the same port, `4566`.

<details>
<summary>Other ways to install</summary>

```sh
brew install stackshy/tap/cloudemu                                                  # Homebrew
curl -fsSL https://raw.githubusercontent.com/stackshy/cloudemu/HEAD/install.sh | sh # checks SHA-256
go install github.com/stackshy/cloudemu/v2/cmd/cloudemu@latest                       # Go 1.25+
```

Then `cloudemu serve`, or `cloudemu start` to run in the background and `eval "$(cloudemu env)"` to point your shell at it. OCI is opt-in: `--providers aws,azure,gcp,oci` (port `4571`). Apple Silicon: add `--platform linux/amd64` to `docker run` if the image does not start.
</details>

## Connect your code

Build your client as in production. Change only the endpoint.

<details>
<summary><img src="docs/assets/readme/icons/amazonwebservices.svg" width="20" height="20" align="top" alt=""> <b>Any AWS SDK or CLI</b> — one env var</summary>

```sh
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
```

Recent AWS SDKs and the AWS CLI read `AWS_ENDPOINT_URL`, so most apps need no code change.
</details>

<details>
<summary><img src="docs/assets/readme/icons/go.svg" width="20" height="20" align="top" alt=""> <b>Go</b></summary>

```go
client := s3.NewFromConfig(cfg, func(o *s3.Options) {
    o.BaseEndpoint = aws.String("http://127.0.0.1:4566")
    o.UsePathStyle = true
})
```
</details>

<details>
<summary><img src="docs/assets/readme/icons/python.svg" width="20" height="20" align="top" alt=""> <b>Python</b></summary>

```python
s3 = boto3.client("s3", endpoint_url="http://127.0.0.1:4566",
                  aws_access_key_id="test", aws_secret_access_key="test",
                  region_name="us-east-1")
```
</details>

<details>
<summary><img src="docs/assets/readme/icons/nodedotjs.svg" width="20" height="20" align="top" alt=""> <b>Node.js</b></summary>

```js
const s3 = new S3Client({
  endpoint: "http://127.0.0.1:4566", forcePathStyle: true, region: "us-east-1",
  credentials: { accessKeyId: "test", secretAccessKey: "test" },
});
```
</details>

<details>
<summary><img src="docs/assets/readme/icons/googlecloud.svg" width="20" height="20" align="top" alt=""> <b>Google Cloud</b></summary>

```go
gcs, _ := storage.NewClient(ctx,
    option.WithEndpoint("http://127.0.0.1:4569"),
    option.WithoutAuthentication())
```
</details>

<details>
<summary><img src="docs/assets/readme/icons/microsoftazure.svg" width="20" height="20" align="top" alt=""> <b>Azure</b></summary>

```go
// ARM endpoint override. Port 4568 is HTTPS with a self-signed cert.
cloudCfg := cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
    cloud.ResourceManager: {Endpoint: "https://127.0.0.1:4568", Audience: "https://management.azure.com"},
}}
```
</details>

<details>
<summary><img src="docs/assets/readme/icons/terraform.svg" width="20" height="20" align="top" alt=""> <b>Terraform / OpenTofu</b></summary>

```sh
ln -s "$PWD/contrib/terraform/cloudemu-tf" /usr/local/bin/cloudemu-tf
cloudemu-tf init && cloudemu-tf apply
```

Your config needs only `provider "aws" {}`. CI checks that a second apply is a no-op. [docs/terraform.md](docs/terraform.md)
</details>

<details>
<summary><img src="docs/assets/readme/icons/kubernetes.svg" width="20" height="20" align="top" alt=""> <b>Kubernetes</b></summary>

Create an EKS, AKS or GKE cluster through the cloud API, take its kubeconfig, and use `kubectl` as usual. A Deployment brings its Pods to Running. Watch streams work, so `client-go` informers work.
</details>

<details>
<summary><img src="docs/assets/readme/icons/go.svg" width="20" height="20" align="top" alt=""> <b>Go tests, no container</b></summary>

For Go unit tests in code that already imports cloudemu. To integrate an app, use the server.

```go
ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
defer ts.Close()
// point the SDK's BaseEndpoint at ts.URL
```

Or start the container from your test suite with [contrib/testcontainers](contrib/testcontainers).
</details>

S3 tip: use `127.0.0.1`, or turn on path-style addressing. With `localhost`, the Go and JS SDKs put the bucket in the hostname, which does not resolve. A full runnable app: [examples/local-dev](examples/local-dev).

## What you get

**77 AWS · 78 Azure · 57 Google Cloud · 10 OCI services**, plus a Kubernetes data plane. Storage, databases, compute, containers, queues and events, networking, IAM, KMS and secrets, analytics, AI/ML (Bedrock, SageMaker, Vertex AI, Azure OpenAI) and billing. The list is generated from the code, so it never claims what the code does not do: **[docs/coverage](docs/coverage/README.md)**.

- **Services talk to each other.** S3 notifications, SNS fan-out, EventBridge, Lambda event sources, Step Functions, API Gateway → Lambda, CloudFormation, Event Grid, Pub/Sub push.
- **Real engines, if you want them.** The `:engines` image runs your Lambda code, real Redis, Postgres and MySQL, and real containers for ECS and Cloud Run.
- **Auth when you need it.** `--enforce-auth` checks SigV4 and IAM policies on every AWS call.
- **State you control.** Seed from JSON, reset between tests, snapshot, rewind and fork with `--persist`.
- **Realistic behavior.** Added latency, `CREATING → ACTIVE` transitions, record and replay with `--vcr`.
- **Extra tools.** `cloudemu net` explains why A can or cannot reach B. `cloudemu cost` prices what you created.

<details>
<summary>Limitations</summary>

- State is in memory and is lost on exit, unless you turn on persistence.
- Auth is off by default. With `--enforce-auth`, GCP, OCI and Kubernetes are still not checked, and Azure RBAC is not enforced.
- Schedulers (EventBridge Scheduler, Cloud Scheduler, Cloud Tasks) store schedules but never fire them.
- SNS HTTP and email subscriptions send nothing. Secrets Manager rotation does not call a Lambda.
- Fault injection and the fake clock work only in Go library mode. There is no web UI.
</details>

## For AI agents

To make an app use cloudemu:

1. Run the server: `docker run -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 ghcr.io/stackshy/cloudemu:latest`.
2. Change only configuration: `AWS_ENDPOINT_URL=http://127.0.0.1:4566` with `AWS_ACCESS_KEY_ID=test` and `AWS_SECRET_ACCESS_KEY=test`. GCP: `option.WithEndpoint("http://127.0.0.1:4569")`. Azure ARM: `https://127.0.0.1:4568`.
3. Run the app as it normally runs (`go run`, `npm start`, `docker compose up`, Terraform).
4. Check support in [`docs/coverage/coverage.json`](docs/coverage/coverage.json). Do not guess from prose.

Do not add a `_test.go` file, import the Go module or mock SDK clients to integrate an app. More: [`llms.txt`](llms.txt) · [`AGENTS.md`](AGENTS.md) · [docs/integration.md](docs/integration.md)

## Docs

[Getting started](docs/getting-started.md) · [Server](docs/standalone-server.md) · [Terraform](docs/terraform.md) · [Persistence](docs/persistence.md) · [Integrations](docs/service-integrations.md) · [Auth](docs/auth.md) · [Real engines](docs/real-engines.md) · [Architecture](docs/architecture.md) · [Chaos](docs/chaos.md) · [Topology](docs/topology.md)

## Community

<p align="center">
  <a href="https://star-history.com/#stackshy/cloudemu&Date">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=stackshy/cloudemu&type=Date&theme=dark">
      <img src="https://api.star-history.com/svg?repos=stackshy/cloudemu&type=Date" alt="Star history" width="620">
    </picture>
  </a>
</p>

<p align="center">
  <a href="https://github.com/stackshy/cloudemu/pkgs/container/cloudemu"><img src="https://raw.githubusercontent.com/stackshy/cloudemu/readme-stats/downloads.svg" alt="Docker pulls and binary downloads" width="620"></a>
</p>

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md), then pick a [good first issue](https://github.com/stackshy/cloudemu/issues?q=is%3Aopen+label%3A%22good+first+issue%22). Security reports: [SECURITY.md](SECURITY.md).

cloudemu is free and MIT licensed, and it will stay that way. If it saves your team a cloud bill or a flaky CI run, [sponsor the project](https://github.com/sponsors/NitinKumar004). Talks, workshops and partnerships: [connect@cloudemu.info](mailto:connect@cloudemu.info).

