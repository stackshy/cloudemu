# AGENTS.md

This page is for AI agents that change the cloudemu repository. People start with [CONTRIBUTING.md](CONTRIBUTING.md).

> **Do you only want an app to use cloudemu?** Then don't change this repository. Run the binary or the Docker image and change the endpoint of the app's SDK (`AWS_ENDPOINT_URL` or `o.BaseEndpoint`, `option.WithEndpoint`, or the Azure ARM endpoint). [llms.txt](llms.txt) has the exact settings, and [docs/getting-started.md](docs/getting-started.md) the details. Running cloudemu inside the process (`httptest.NewServer` or the typed Go API) is only for Go unit tests in code that already imports it.

## What cloudemu is

cloudemu is a local emulator of the AWS, Azure, GCP, OCI and Kubernetes **APIs**. It runs as a server that any app in any language can use (`cloudemu serve` or the Docker image `ghcr.io/stackshy/cloudemu`), as an HTTP server inside a Go process, or through the typed Go API. It follows the rules of the real services and keeps their state in memory, but by default it runs no workloads or containers, checks no credentials and enforces no quotas.

`--enforce-auth` turns on the credential check, and the `:engines` image runs real workloads. State is gone on exit unless you save it: to one JSON file (`snapshot save` and `load`, the `/_cloudemu/snapshot` endpoint, the `persist` package) or to a state directory that each save updates (`--persist`). A restore brings back all four providers with the same IDs. The [README](README.md) has the full scope.

## Where the capabilities are

To find out what cloudemu can do, read the generated files, not the prose:

- [docs/coverage/coverage.json](docs/coverage/coverage.json) has every service, operation and provider. Parse this one.
- [docs/coverage/README.md](docs/coverage/README.md) is the same for people, with the native name in each cloud.

`go generate` makes them from the driver interfaces in `services/*/driver`, so they never list something the code lacks. No cloud is complete: `coverage.json` lists the services and operations each one has. OCI (`providers/oci/`) has the fewest; a service that is not built yet is a `nil` field there.

## How a call travels

1. The server (`server/`) finds the handler of the service and does the checks that every service needs.
2. The handler (`server/<cloud>/<native>/`) translates HTTP into a driver call. It holds no rules and no state.
3. The driver (`services/<svc>/driver/`) is the Go interface of the service.
4. The interceptors (`features/intercept`, generated into `intercept_gen.go`) run around every driver call. They record, delay or fail it.
5. The provider (`providers/{aws,azure,gcp,oci}/<native>/`) does the work and keeps the state in memory.

Go code that uses cloudemu as a library starts at step 3. More: [docs/architecture.md](docs/architecture.md).

## Where a change goes

- A wrong field name or status code in the answer: the handler.
- Behavior that differs from the real cloud, such as validation, defaults and not-found checks: the provider.
- A missing operation: the driver first, then the provider, then the handler.
- Something that has to happen on every call: an interceptor.

[Architecture details](docs/architecture-details.md) shows how to add an operation step by step, and [Structure](docs/STRUCTURE.md) says what files are called. Follow [the rules](docs/architecture.md#the-rules): they are the source of truth, and tests named `TestGuard...` check them. If one fails, its message says what to do.

## Build, test, lint

```bash
go build ./...
go test ./...
golangci-lint run --timeout=9m ./...
```

Run all three before you propose a change. Lint must report 0 issues.

## Tests that protect every fix

Every PR adds or keeps the tests for what it changes. There are two kinds:

- Real-user tests run real SDKs, CLIs and Terraform against the `cloudemu serve` binary and the Docker image. They also cover the in-process server, the typed Go library, and saving and restoring state.
- Guard tests check the architecture rules.

A broken rule or a broken real-user flow fails CI; no check is report-only. How to write and run them: [Testing like a real user](docs/contributing/testing.md).

## Conventions that matter

- **Do it for all clouds.** Behavior you add to one provider goes into AWS, Azure and GCP, unless the capability doesn't exist there.
- **Regenerate coverage.** If you change a `services/*/driver` interface or wire a service into a provider factory, run `go generate ./...` and commit the new `docs/coverage/`.
- **Limits of a service** are written by hand in `docs/coverage/nongoals/<service>.md`, and the generator copies them into the page. Everything else in `docs/coverage/` is generated. Do not edit it by hand.
- **Use `config.FakeClock`** in tests that depend on time.
