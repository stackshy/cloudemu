# CloudEmu Documentation

CloudEmu is an in-memory emulator for the AWS, Azure, GCP, OCI and Kubernetes APIs. You can run it as a standalone server (`cloudemu serve` or the `ghcr.io/stackshy/cloudemu` Docker image) and point an app in any language at a local endpoint. From Go you can also use it in-process, through the SDK-compat HTTP server or the typed Go API. Either way you test and develop without a cloud account, network access or a bill. Drivers are in-memory by default; when you need real workloads, you can back them with opt-in [real engines](features.md#11-real-data-plane-engines-opt-in) (real SQL, Redis or function code).

## Use CloudEmu

- [Getting Started](getting-started.md): installation, creating providers, basic examples, configuration
- [Standalone Server](standalone-server.md): run CloudEmu as a local dev cloud (`cloudemu serve` / Docker) and point any language at it
- [Integration](integration.md): connect your existing app and tests to CloudEmu
- [Terraform / OpenTofu](terraform.md): run Terraform/OpenTofu against CloudEmu (the `cloudemu-tf` wrapper or a manual provider config)
- [SDK Server](sdk-server.md): the in-process SDK-compatible HTTP server (use the real aws-sdk-go-v2 against CloudEmu)
- [Services](services.md): curated per-provider resource reference for the core service categories
- [Capability coverage](coverage/README.md): every service and operation, generated from the code
- [Features](features.md): auto-metrics, alarm evaluation, IAM policy checks, FIFO dedup, cost tracking, and more
- [Chaos](chaos.md): fault, latency and throttling injection, in Go, over HTTP and from the command line
- [Persistence](persistence.md): snapshot and restore the whole emulator's state (opt-in, keeps resource IDs)
- [Auth and IAM](auth.md): opt-in request authentication and IAM authorization (`--enforce-auth`)
- [Topology](topology.md): the network topology engine
- [Service integrations](service-integrations.md): cross-service deliveries that run in server mode, and what is not wired
- [Real engines](real-engines.md): the `:engines` image and what each engine runs
- [Breaking changes](breaking-changes.md): what changes on purpose in the next release

## Change CloudEmu

- [Architecture](architecture.md): how CloudEmu works, with one picture. Start here
- [Architecture details](architecture-details.md): adding an operation step by step, saving, locks and background work
- [Structure & Naming](STRUCTURE.md): service names, file naming, per-directory layout, and where new code goes
- [Architecture rules](architecture-rules.md): the rules the guard tests enforce, open issues and known gaps
- [Testing like a real user](real-user-tests.md): the tests with real SDKs, CLIs and Terraform, for contributors
- [OCI Conventions](oci-conventions.md): the rules every OCI service implementation follows

## Quick Links

| Topic | Link |
|-------|------|
| Creating an AWS provider | [Getting Started](getting-started.md#creating-providers) |
| All service operations | [Capability coverage](coverage/README.md) |
| Core service categories | [Services Reference](services.md#master-table) |
| Using real AWS SDK clients | [SDK Server](sdk-server.md) |
| Running Terraform/OpenTofu | [Terraform](terraform.md) |
| Integrating into your app | [Integration](integration.md) |
| Auto-metric generation | [Features](features.md#1-auto-metric-generation) |
| Error injection and rate limiting | [Features](features.md#8-interceptors-recording-metrics-rate-limiting-error-injection) |
| How interceptors run | [Architecture details](architecture-details.md#interceptors) |
| Cost tracking | [Features](features.md#7-cost-tracking) |
| Real data-plane engines | [Real engines](real-engines.md) |
| Auth and IAM enforcement | [Auth and IAM](auth.md) |
| Service integrations | [Service integrations](service-integrations.md) |
| Snapshot & restore state | [Persistence](persistence.md) |
| Configuration options | [Getting Started](getting-started.md#configuration-options) |
| Package structure | [Architecture details](architecture-details.md#package-map) |
