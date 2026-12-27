# AGENTS.md

Guidance for AI agents working in the cloudemu repository. (Human contributors: see [CONTRIBUTING.md](CONTRIBUTING.md).)

> **Integrating cloudemu into an existing service = an endpoint override on the already-running service** (`AWS_ENDPOINT_URL` / `o.BaseEndpoint`, `option.WithEndpoint`, or the Azure ARM endpoint override). Server mode (run the binary/Docker image and point real code at the printed endpoints) is the default for integration/E2E; library/in-process mode (`httptest.NewServer`, typed Go API) is for Go unit tests written inside cloudemu-aware code. Details: [docs/integration.md](docs/integration.md).

## What cloudemu is

A local, in-memory emulator for the AWS, Azure, GCP, OCI, and Kubernetes **APIs**. It runs three ways: as a standalone server (the `cloudemu serve` binary or the `ghcr.io/stackshy/cloudemu` Docker image) that any app in any language points at, and in-process from Go via either the SDK-compat HTTP server or the typed Go API. It emulates control surfaces, not a real cloud — by default it does not run workloads/containers, authenticate requests, or enforce quotas. `--enforce-auth` turns on authentication, and the `:engines` image runs real workloads. State is in-memory and resettable, so it is ephemeral by default (lost on process exit unless saved); persistence is opt-in — the whole emulator's state can be snapshotted to one JSON file (`snapshot save`/`load`, the `/_cloudemu/snapshot` endpoint, the `persist` package) or kept in a state directory that each save updates (`--persist`), and restored identity-preservingly across all four providers. See the [README](README.md) for the full framing and scope.

## Where the capabilities are

Do not scrape prose to answer "what can cloudemu do." Use the generated, can't-drift sources:

- [docs/coverage/README.md](docs/coverage/README.md) — human index: every service, every operation, native name per provider.
- [docs/coverage/coverage.json](docs/coverage/coverage.json) — the full capability set, machine-readable (parse this instead of scraping the docs).

These are produced from the driver interfaces in `services/*/driver` by `go generate`, so they never promise a capability the code lacks.

## Architecture (one paragraph)

Three layers: a driver interface per service (`services/<svc>/driver/`), the interceptors around every driver call (`features/intercept`, generated into `intercept_gen.go`), and a provider per cloud that does the work and keeps the state in memory (`providers/{aws,azure,gcp,oci}/<native>/`). The wire handlers in `server/<cloud>/<native>/` translate HTTP into driver calls and hold no rules or state. AWS, Azure, and GCP are fully implemented. OCI (`providers/oci/`) is in progress — its foundation is in place and services land one at a time, so a service not yet built reads as `nil`; consult `docs/coverage/` for which ones exist rather than any prose. Full detail: [docs/architecture.md](docs/architecture.md).

## Build, test, lint

```bash
go build ./...
go test ./...
golangci-lint run --timeout=9m ./...
```

Run all three before proposing a change. Lint must be clean (0 issues).

## Tests that protect every fix

Every PR adds or keeps the tests that pin what it changes: real-user tests (real SDKs, CLIs and Terraform against the `cloudemu serve` binary and the Docker image, the in-process server, the typed Go library, and persistence round trips) and guard tests for the architecture rules. A broken rule or a broken real-user flow fails CI; no check is report-only. How to write and run them: [Testing like a real user](docs/real-user-tests.md).

## Conventions that matter

- **Mirror across providers.** A behavior added to one provider should be added to AWS, Azure, and GCP unless the capability genuinely doesn't exist there.
- **Regenerate coverage after interface or wiring changes.** If you touch a `services/*/driver` interface or wire a service into a provider factory, run `go generate ./...` and commit the updated `docs/coverage/` output.
- **Per-service non-goals** are hand-maintained in `docs/coverage/nongoals/<service>.md` and inlined by the generator; the rest of `docs/coverage/` is generated — do not edit it by hand.
- **Deterministic time** via `config.FakeClock` for time-dependent tests.
