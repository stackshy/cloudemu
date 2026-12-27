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
  <a href="https://github.com/stackshy/cloudemu/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/stackshy/cloudemu/ci.yml?branch=development&style=flat-square&labelColor=131816&label=CI" alt="CI"></a>
  <a href="https://app.codecov.io/gh/stackshy/cloudemu"><img src="https://img.shields.io/codecov/c/github/stackshy/cloudemu/development?style=flat-square&labelColor=131816&label=coverage" alt="Coverage"></a>
  <a href="https://pkg.go.dev/github.com/stackshy/cloudemu/v2"><img src="https://img.shields.io/badge/go-reference-ff6b35?style=flat-square&labelColor=131816&logo=go&logoColor=white" alt="Go Reference"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-ff6b35?style=flat-square&labelColor=131816" alt="MIT"></a>
</p>

<p align="center"><a href="https://zop.dev/zopday/app/deploy?image=ghcr.io/stackshy/cloudemu:latest&amp;port=8000"><img src="https://zop.dev/deploytozopday-inkhard.svg" alt="Deploy to Zopday" height="32"></a></p>

<p align="center">
  <a href="#quickstart">Quickstart</a> · <a href="#connect-your-code">Connect your code</a> · <a href="#for-ai-agents">For AI agents</a> · <a href="docs/coverage/README.md">Coverage</a> · <a href="https://cloudemu.info">cloudemu.info</a>
</p>

<br>

<p align="center"><img src="docs/assets/readme/hero.svg" alt="Your code calls one local cloudemu container instead of the real cloud. cloudemu answers from in-memory AWS, Azure, Google Cloud, OCI and Kubernetes." width="860"></p>

<p align="center"><b>220+ services · 4,200+ operations · real wire protocols</b><br><sub>Any SDK in any language works. In production, unset one env var and the same code talks to the real cloud.</sub></p>

<p align="center"><img src="docs/assets/readme/works-with.svg" alt="Works with AWS, Azure, Google Cloud, OCI, Kubernetes, Terraform, OpenTofu and Docker." width="760"></p>

## Quickstart

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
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
pip install cloudemu                                                                # Linux, macOS, Windows
npm install --save-dev cloudemu                                                     # then npx cloudemu serve
curl -fsSL https://raw.githubusercontent.com/stackshy/cloudemu/HEAD/install.sh | sh # checks SHA-256
go install github.com/stackshy/cloudemu/v2/cmd/cloudemu@latest                       # Go 1.25+
```

Then `cloudemu serve`, or `cloudemu start` to run in the background and `eval "$(cloudemu env)"` to point your shell at it (on Windows, use `cloudemu serve`). OCI is opt-in: `--providers aws,azure,gcp,oci` (port `4571`). Apple Silicon: add `--platform linux/amd64` to `docker run` if the image does not start.

The image is `cloudemu/cloudemu` on Docker Hub and `ghcr.io/stackshy/cloudemu` on GitHub. In GitHub Actions, `uses: stackshy/setup-cloudemu@v1` starts cloudemu and sets the endpoints ([setup-cloudemu](https://github.com/marketplace/actions/setup-cloudemu)).
</details>

## Connect your code

Your code stays as it is. Only the endpoint moves, and any credentials work.

```sh
# Every AWS SDK, the AWS CLI and the Terraform AWS provider read these.
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_REGION=us-east-1
```

With those set, most apps need no code change. To set the endpoint in code instead, this is the whole diff:

<img src="docs/assets/readme/icons/go.svg" width="16" height="16" alt=""> **Go** <sub>· checked by the SDK compat suite, [docs/compat](docs/compat/README.md)</sub>

```diff
 client := s3.NewFromConfig(cfg, func(o *s3.Options) {
+    o.BaseEndpoint = aws.String("http://127.0.0.1:4566")
+    o.UsePathStyle = true
 })
```

<img src="docs/assets/readme/icons/python.svg" width="16" height="16" alt=""> **Python** <sub>· runnable app in [examples/local-dev/python](examples/local-dev/python)</sub>

```diff
-s3 = boto3.client("s3")
+s3 = boto3.client("s3", endpoint_url="http://127.0.0.1:4566")
```

<img src="docs/assets/readme/icons/nodedotjs.svg" width="16" height="16" alt=""> **Node.js** <sub>· runnable app in [examples/local-dev/node](examples/local-dev/node)</sub>

```diff
-const s3 = new S3Client({});
+const s3 = new S3Client({ endpoint: "http://127.0.0.1:4566", forcePathStyle: true });
```

<details>
<summary><b>Google Cloud, Azure, Terraform, Kubernetes and Go tests</b></summary>

<br>

<img src="docs/assets/readme/icons/googlecloud.svg" width="16" height="16" alt=""> **Google Cloud** <sub>· Go SDK, checked by the compat suite</sub>

```diff
-gcs, _ := storage.NewClient(ctx)
+gcs, _ := storage.NewClient(ctx,
+    option.WithEndpoint("http://127.0.0.1:4569"),
+    option.WithoutAuthentication())
```

<img src="docs/assets/readme/icons/microsoftazure.svg" width="16" height="16" alt=""> **Azure** <sub>· ARM endpoint override; port 4568 is HTTPS with a self-signed cert</sub>

```go
cloudCfg := cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
    cloud.ResourceManager: {Endpoint: "https://127.0.0.1:4568", Audience: "https://management.azure.com"},
}}
```

<img src="docs/assets/readme/icons/terraform.svg" width="16" height="16" alt=""> **Terraform / OpenTofu** <sub>· CI runs real `tofu init`, `apply`, `plan` and `destroy` against cloudemu</sub>

```sh
ln -s "$PWD/contrib/terraform/cloudemu-tf" /usr/local/bin/cloudemu-tf
cloudemu-tf init && cloudemu-tf apply      # your config needs only: provider "aws" {}
```

<img src="docs/assets/readme/icons/kubernetes.svg" width="16" height="16" alt=""> **Kubernetes** <sub>· client-go tests cover CRUD and informers (watch)</sub>

Create an EKS, AKS or GKE cluster through the cloud API and use its kubeconfig. A Deployment brings its Pods to Running, and watch streams work, so `client-go` informers work.

<img src="docs/assets/readme/icons/go.svg" width="16" height="16" alt=""> **Go tests without a container** <sub>· only for code that already imports cloudemu</sub>

```go
ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
defer ts.Close() // point the SDK's BaseEndpoint at ts.URL
```

To start the container from a Go test suite, use [contrib/testcontainers](contrib/testcontainers).
</details>

S3 tip: use `127.0.0.1`, or turn on path-style addressing. With `localhost`, the Go and JS SDKs put the bucket in the hostname, which does not resolve.

## What you get

**77 AWS · 78 Azure · 57 Google Cloud · 10 OCI services**, plus a Kubernetes data plane. Storage, databases, compute, containers, queues and events, networking, IAM, KMS and secrets, analytics, AI/ML (Bedrock, SageMaker, Vertex AI, Azure OpenAI) and billing. The list is generated from the code, so it never claims what the code does not do: **[docs/coverage](docs/coverage/README.md)**.

- **Services talk to each other.** S3 notifications, SNS fan-out, EventBridge, Lambda event sources, Step Functions, API Gateway → Lambda, CloudFormation, Event Grid, Pub/Sub push.
- **Real engines, if you want them.** The `:engines` image runs your Lambda code, real Redis, Postgres and MySQL, and real containers for ECS and Cloud Run.
- **Auth when you need it.** `--enforce-auth` checks SigV4 and IAM policies on every AWS call.
- **State you control.** Seed from JSON, reset between tests, snapshot, rewind and fork. Keep everything across restarts with `--persist`.
- **Realistic behavior.** Added latency, `CREATING → ACTIVE` transitions, record and replay with `--vcr`.
- **Extra tools.** `cloudemu net` explains why A can or cannot reach B. `cloudemu cost` prices what you created. `cloudemu inject` and `cloudemu chaos` make API calls fail or slow down.

<details>
<summary>Limitations</summary>

- State is in memory and is lost on exit, unless you turn on persistence.
- Auth is off by default. With `--enforce-auth` every cloud checks who is calling, but only AWS checks what the caller may do.
- Schedulers (EventBridge Scheduler, Cloud Scheduler, Cloud Tasks) store schedules but never fire them.
- SNS email and SMS subscriptions send nothing. Secrets Manager rotation does not call a Lambda.
- The fake clock works only in Go library mode. There is no web UI.
</details>

## For AI agents

To make an app use cloudemu:

1. Run the server: `docker run -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu`.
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

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md), then pick a [good first issue](https://github.com/stackshy/cloudemu/issues?q=is%3Aopen+label%3A%22good+first+issue%22). Security reports: [SECURITY.md](SECURITY.md).

cloudemu is free and MIT licensed, and it will stay that way. If it saves your team a cloud bill or a flaky CI run, [sponsor the project](https://github.com/sponsors/NitinKumar004). Talks, workshops and partnerships: [connect@cloudemu.info](mailto:connect@cloudemu.info).

