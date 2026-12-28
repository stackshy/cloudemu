# CloudEmu documentation

I want to ...

- [start it and connect my app](getting-started.md). New here? This is the page.
- [run it as a server](server.md): install, test data, resets, and every flag.
- [use it inside a Go test](go-tests.md): real SDK clients, without a container.
- [run Terraform or the Azure CLI](terraform.md) against it.
- [deploy to a cluster](kubernetes.md) with `kubectl` and Helm.
- [see what it can do](services.md): the services of each cloud, and where they differ from the real ones.
- [look up one operation](coverage/README.md): the full list, made from the code.
- [try alarms, failures and more](features.md): break S3 on purpose, ask why A can't reach B, estimate the cost.
- [keep my data](persistence.md) over a restart, or go back to a saved state.
- [test my IAM policies](auth.md): check credentials and permissions.
- [run real databases, functions and containers](real-engines.md) behind it.
- [update to a new version](breaking-changes.md): what to change.

## Change CloudEmu

Read [CONTRIBUTING](../CONTRIBUTING.md) first. Then: [how it works](architecture.md), [how to add an operation](architecture-details.md), [where a file goes](STRUCTURE.md), [the rules that tests enforce](architecture-rules.md), [how to test](contributing/testing.md) and [how to add an Oracle Cloud service](contributing/oci.md).
