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

<p align="center"><img src="docs/assets/readme/undo-destroy.gif" alt="A terminal: an order is in a DynamoDB table, cloudemu snapshot save, terraform destroy removes three resources, cloudemu snapshot load, and the order is back. terraform plan answers: No changes." width="760"></p>

<p align="center"><b>Undo a <code>terraform destroy</code></b><br><sub>Save your local cloud, break it, and load it again. Your data comes back too. <a href="docs/server.md#save-points">How to do it</a></sub></p>

<br>

<p align="center"><img src="docs/assets/readme/hero.svg" alt="Your code calls one local cloudemu container instead of the real cloud. cloudemu answers from in-memory AWS, Azure, Google Cloud, OCI and Kubernetes." width="860"></p>

<p align="center"><b>230+ services, 4,500+ operations</b><br><sub>Use any SDK in any language. In production, unset one env var and the same code talks to the real cloud.</sub></p>

<p align="center"><img src="docs/assets/readme/works-with.svg" alt="Works with AWS, Azure, Google Cloud, OCI, Kubernetes, Terraform, OpenTofu and Docker." width="760"></p>

## Quickstart

Start it:

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

Then use the AWS CLI as you always do, with one extra option:

```sh
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
aws --endpoint-url http://127.0.0.1:4566 s3 mb s3://demo
aws --endpoint-url http://127.0.0.1:4566 s3 ls
```

You see your `demo` bucket. It lives in memory and is gone when you stop the container. To start over without a restart, run `curl -X POST http://127.0.0.1:4566/_cloudemu/reset`.

Each cloud has its own port:

- AWS: `http://127.0.0.1:4566`
- Azure: `https://127.0.0.1:4568`
- Google Cloud: `http://127.0.0.1:4569`
- Kubernetes: `https://127.0.0.1:4570`
- OCI: `http://127.0.0.1:4571`

OCI is off until you ask for it with `--providers aws,azure,gcp,oci`. If you come from LocalStack, AWS is on the port you already use.

<details>
<summary>Install it without Docker</summary>

```sh
brew install stackshy/tap/cloudemu                                                  # Homebrew
pip install cloudemu                                                                # Linux, macOS, Windows
npm install --save-dev cloudemu                                                     # then npx cloudemu serve
curl -fsSL https://raw.githubusercontent.com/stackshy/cloudemu/HEAD/install.sh | sh # checks SHA-256
go install github.com/stackshy/cloudemu/v2/cmd/cloudemu@latest                       # Go 1.25+
```

`cloudemu serve` runs in your terminal. On Linux and macOS, `cloudemu start` runs it in the background, and `eval "$(cloudemu env)"` points your shell at it.

If the Docker image does not start on Apple Silicon, add `--platform linux/amd64`. The same image is on GitHub as `ghcr.io/stackshy/cloudemu`. In GitHub Actions, `uses: stackshy/setup-cloudemu@v1` starts cloudemu and sets the endpoints ([setup-cloudemu](https://github.com/marketplace/actions/setup-cloudemu)).
</details>

## Connect your code

Your app keeps its code. You only tell its SDK where to send the calls, and any credentials will do.

For AWS, that is an environment variable. Current AWS SDKs and the AWS CLI read it by themselves (for Terraform, see below):

```sh
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
export AWS_REGION=us-east-1 AWS_DEFAULT_REGION=us-east-1   # Python reads the second one
```

Would you rather set it in code? This is all that changes:

<img src="docs/assets/readme/icons/go.svg" width="16" height="16" alt=""> **Go**

```diff
 client := s3.NewFromConfig(cfg, func(o *s3.Options) {
+    o.BaseEndpoint = aws.String("http://127.0.0.1:4566")
+    o.UsePathStyle = true
 })
```

<img src="docs/assets/readme/icons/python.svg" width="16" height="16" alt=""> **Python** <sub>([full example](examples/local-dev/python))</sub>

```diff
-s3 = boto3.client("s3")
+s3 = boto3.client("s3", endpoint_url="http://127.0.0.1:4566")
```

<img src="docs/assets/readme/icons/nodedotjs.svg" width="16" height="16" alt=""> **Node.js** <sub>([full example](examples/local-dev/node))</sub>

```diff
-const s3 = new S3Client({});
+const s3 = new S3Client({ endpoint: "http://127.0.0.1:4566", forcePathStyle: true });
```

<details>
<summary><b>Google Cloud, Azure, Terraform, Kubernetes and Go tests</b></summary>

<br>

<img src="docs/assets/readme/icons/googlecloud.svg" width="16" height="16" alt=""> **Google Cloud**

```diff
-gcs, _ := storage.NewClient(ctx)
+gcs, _ := storage.NewClient(ctx,
+    option.WithEndpoint("http://127.0.0.1:4569/storage/v1/"),
+    option.WithoutAuthentication())
```

<img src="docs/assets/readme/icons/microsoftazure.svg" width="16" height="16" alt=""> **Azure**

```go
cloudCfg := cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
    cloud.ResourceManager: {Endpoint: "https://127.0.0.1:4568", Audience: "https://management.azure.com"},
}}
```

This port is HTTPS with a certificate cloudemu makes itself. [How to trust it](docs/connect.md#the-azure-certificate).

<img src="docs/assets/readme/icons/terraform.svg" width="16" height="16" alt=""> **Terraform and OpenTofu**

```sh
ln -s "$PWD/contrib/terraform/cloudemu-tf" /usr/local/bin/cloudemu-tf
cloudemu-tf init && cloudemu-tf apply      # your config needs only: provider "aws" {}
```

Azure and Google Cloud work too: see [Connect your code](docs/connect.md#terraform).

<img src="docs/assets/readme/icons/kubernetes.svg" width="16" height="16" alt=""> **Kubernetes**

Create an EKS, AKS or GKE cluster through the cloud API and use its kubeconfig with `kubectl` or `client-go`. Deploy something and its Pods go to Running. Watches work, so informers do too.

<img src="docs/assets/readme/icons/go.svg" width="16" height="16" alt=""> **Go tests without a container**

```go
ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
defer ts.Close() // point the SDK's BaseEndpoint at ts.URL
```

This is for Go code that already imports cloudemu. To start the container from a Go test suite, use [contrib/testcontainers](contrib/testcontainers).
</details>

S3 on `localhost` needs path-style addressing in the Go and JS SDKs. Otherwise they look for a host called `demo.localhost`. With `127.0.0.1` you don't have to think about it.

## What you get

New to it? [Services](docs/services.md) gives you the overview.

There are 77 AWS, 86 Azure, 60 Google Cloud and 10 OCI services, and Kubernetes clusters you can deploy to. [Look up a service or operation](docs/coverage/README.md). That list is generated from the code.

Services work together as they do in the cloud. Upload a file to S3 and your Lambda gets the event. Publish to SNS and the message lands in SQS. Step Functions, EventBridge, Event Grid and Pub/Sub push deliver too. [All the connections](docs/services.md#they-react-to-each-other).

You can also:

- fill it with test data from a JSON file, reset it between tests, or save a state and come back to it later ([server](docs/server.md#load-test-data))
- keep everything across restarts with `--persist` ([how](docs/server.md#keep-your-data))
- run your real Lambda code, Redis, Postgres, MySQL and containers with the `:engines` image ([how](docs/server.md#run-real-databases-functions-and-containers))
- check signatures and IAM policies with `--enforce-auth` ([how](docs/features.md#test-your-iam-policies))
- make calls fail or slow down with `cloudemu inject` and `cloudemu chaos` ([features](docs/features.md#break-a-service))
- ask why one machine can't reach another with `cloudemu net` ([features](docs/features.md#can-a-reach-b))
- see what your setup would cost with `cloudemu cost`

### What it does not do

- State is in memory. It is gone on exit unless you turn on persistence.
- Anyone gets in until you use `--enforce-auth`. With it, every cloud checks who is calling, but only AWS checks what the caller may do.
- EventBridge Scheduler, Cloud Scheduler and Cloud Tasks keep your schedules but never fire them.
- SNS sends no email or SMS. Secrets Manager does not call your rotation Lambda.
- You can move the clock only from Go, not on a running server.
- There is no web UI.

## For AI agents

To make an app use cloudemu:

1. Run the server: `docker run -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu`.
2. Change only configuration: `AWS_ENDPOINT_URL=http://127.0.0.1:4566` with `AWS_ACCESS_KEY_ID=test` and `AWS_SECRET_ACCESS_KEY=test`. GCP: `option.WithEndpoint("http://127.0.0.1:4569")` and `option.WithoutAuthentication()`; a Cloud Storage client needs `http://127.0.0.1:4569/storage/v1/`. Azure ARM: `https://127.0.0.1:4568`.
3. Run the app as it normally runs (`go run`, `npm start`, `docker compose up`, Terraform).
4. Check support in [`docs/coverage/coverage.json`](docs/coverage/coverage.json). Do not guess from prose.

Do not add a `_test.go` file, import the Go module or mock SDK clients to integrate an app. More: [`llms.txt`](llms.txt) · [`AGENTS.md`](AGENTS.md) · [docs/getting-started.md](docs/getting-started.md)

## Docs

New here? Read [Getting started](docs/getting-started.md). To see how it works inside, read [Architecture](docs/architecture.md). [All pages](docs/README.md).

## Community

<p align="center">
  <a href="https://star-history.com/#stackshy/cloudemu&Date">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=stackshy/cloudemu&type=Date&theme=dark">
      <img src="https://api.star-history.com/svg?repos=stackshy/cloudemu&type=Date" alt="Star history" width="620">
    </picture>
  </a>
</p>

Want to help? Read [CONTRIBUTING.md](CONTRIBUTING.md), then pick a [good first issue](https://github.com/stackshy/cloudemu/issues?q=is%3Aopen+label%3A%22good+first+issue%22). Found a security problem? See [SECURITY.md](SECURITY.md).

cloudemu is free, MIT licensed, and stays that way. If it saves your team money, you can [sponsor it](https://github.com/sponsors/NitinKumar004). Talks, workshops and partnerships: [connect@cloudemu.info](mailto:connect@cloudemu.info).

