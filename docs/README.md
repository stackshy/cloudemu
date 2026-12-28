# CloudEmu documentation

New here? Start with [Getting started](getting-started.md). It takes a few minutes.

## Use CloudEmu

**Get it running**

- [Getting started](getting-started.md): start it, make a bucket, run your app
- [Connect your app](integration.md): the few lines to change for AWS, Azure, Google Cloud and Databricks
- [The server](standalone-server.md): Docker, saving your data, resetting between tests
- [Terraform and OpenTofu](terraform.md), and the Azure CLI
- [Inside a Go test](sdk-server.md): real SDK clients without a separate server

**See what it can do**

- [What CloudEmu can do](capabilities.md): an overview by cloud, to see whether it fits
- [Services](services.md): the common services, and where they differ from the real cloud
- [Kubernetes](kubernetes.md): clusters you can deploy to with `kubectl` and Helm
- [Oracle Cloud](oci-services.md): what the OCI services do
- [All operations](coverage/README.md): the full list, made from the code
- [Features](features.md): metrics, alarms, permissions, costs and more
- [Service integrations](service-integrations.md): an S3 upload that starts a Lambda, and what else reaches what
- [Real engines](real-engines.md): real Postgres, MySQL, Redis, functions and containers

**Solve a problem**

- [Can A reach B?](topology.md): check your security groups and routes
- [Chaos](chaos.md): make calls fail or slow, and see how your app copes
- [Persistence](persistence.md): keep, save and restore the state
- [Auth](auth.md): check credentials and IAM policies

**Look something up**

- [Server reference](standalone-server-reference.md): every flag and every `/_cloudemu` call
- [Breaking changes](breaking-changes.md): what to change when you update

## Change CloudEmu

Read [CONTRIBUTING](../CONTRIBUTING.md) first, then:

- [Architecture](architecture.md): how it works, with one picture
- [Architecture details](architecture-details.md): add an operation step by step, and how saving, locks and timers work
- [Structure](STRUCTURE.md): where a file goes and what it's called
- [Architecture rules](architecture-rules.md): the rules that tests enforce, and known gaps
- [Testing like a real user](real-user-tests.md): the tests with real SDKs, tools and Terraform
- [OCI conventions](oci-conventions.md): how to add an Oracle Cloud service
