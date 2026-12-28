# Architecture

## Overview

CloudEmu keeps what a service does separate from which cloud provides it. There are three layers: a provider-agnostic portable API, a small driver interface per service, and an in-memory provider mock per cloud. Every provider implements the same driver interface, so the cross-cutting behaviors (recording, metrics, rate limiting, error injection, latency) and the wire servers work the same way for every cloud.

AWS, Azure and GCP are fully implemented. OCI is a fourth provider that is still being built (see [below](#fourth-provider-oci-in-progress)). The generated [capability coverage](coverage/README.md) is the source of truth for which services exist.

## The three layers

```mermaid
flowchart TB
    L1["<b>Layer 1 · Portable API</b> · services/&lt;svc&gt;<br/>optional wrapper: recording · metrics · rate limiting · error injection · latency<br/>provider-agnostic (the same wrapper works over S3, Blob, or GCS)"]
    L2{{"<b>Layer 2 · Driver interface</b> · services/&lt;svc&gt;/driver<br/>a minimal Go contract per service · no cloud SDK types"}}
    L3["<b>Layer 3 · Provider mock</b> · providers/&lt;cloud&gt;/&lt;service&gt;<br/>an in-memory backend, one per cloud (aws · azure · gcp · oci)"]
    S[("State: internal/memstore Store&lt;V&gt;<br/>or an opt-in real engine")]

    L1 -->|delegates to| L2
    L3 -. implements .-> L2
    L3 -->|reads / writes| S
```

- Layer 1, portable API (`services/storage`, `services/compute`, `services/database`, …). Each portable type wraps a driver and adds the cross-cutting behaviors above to every call. It doesn't depend on a provider, and it is optional: wrap a driver with it when you want those behaviors. For example, `storage.Bucket` wraps any `driver.Bucket`, whether that is S3, Blob or GCS.
- Layer 2, driver interface (`services/<svc>/driver/driver.go`). This is the core of the design: a small Go interface listing the operations every provider must implement (`CreateBucket`, `PutObject`, …), using plain Go types. Everything that touches state goes through a driver.
- Layer 3, provider mock (`providers/{aws,azure,gcp,oci}/<service>`). The implementation for one cloud. It implements the driver interface and keeps state in `internal/memstore.Store[V]`, a generic thread-safe in-memory store, or in a [real engine](#real-data-plane-engines) if you opt in.

## How a call reaches state

There are two entry points, and both end at the driver interface:

```mermaid
flowchart LR
    SDK["Real SDK / CLI / IaC<br/>(any language)"] -->|"HTTP · native protocol"| WH["Wire handler<br/>server/&lt;cloud&gt;/&lt;service&gt;"]
    Go["Go code / tests"] -->|typed call| PW["Portable wrapper<br/>services/&lt;svc&gt; · optional"]
    Go -.->|or straight to the mock| DRV
    WH --> DRV{{"Driver<br/>interface"}}
    PW --> DRV
    DRV -. implemented by .-> MOCK["Provider mock<br/>providers/&lt;cloud&gt;/…"]
    MOCK -->|default| MEM[("memstore")]
    MOCK -.->|"opt-in With&lt;X&gt;Engine"| ENG[("real engine")]
```

- Standalone / SDK path. A real `aws-sdk-go-v2`, `azure-sdk-for-go` or `cloud.google.com/go` client (or a CLI, or an IaC tool) sends an HTTP request in the cloud's native wire format. The matching wire handler decodes it and calls the driver. You only change the client's endpoint. See [sdk-server.md](sdk-server.md) and [standalone-server.md](standalone-server.md).
- Typed Go path. `cloudemu.NewAWS().S3.CreateBucket(...)` calls a provider mock (a driver implementation) directly. Wrap it in the portable API first (`storage.New(mock, …)`) if you want recording, metrics, rate limiting, injection or latency on those calls.

In both cases the request reaches the driver interface, the provider mock handles it, and state lives in `memstore` unless a real engine is wired in.

## Real data-plane engines

Normally the provider mock's data path is `memstore`. Passing a `config.With<X>Engine` option sends that path to an opt-in real engine instead: real Postgres/MySQL, Redis, function runtimes, Docker compute/containers, or filesystem-backed object bytes. Clients then run real workloads against the emulator. If you don't set one (the default), everything stays in memory. Engine code lives in the sibling modules `contrib/realengine` (no Docker) and `contrib/dockerengine` (Docker). `Provider.Close()` shuts down every wired engine via `Options.EngineClosers()`. The full list is in [features.md: Real Data-Plane Engines](features.md#11-real-data-plane-engines-opt-in).

## Cross-service engines

Some features need to read several drivers at once. They sit next to the portable API and use the Layer 2 interfaces directly (never concrete provider types), which is why they work the same across clouds:

```mermaid
flowchart LR
    subgraph drivers["Driver interfaces (Layer 2)"]
        C["compute"]
        N["networking"]
        D["dns"]
        R["all service drivers"]
    end
    T["features/topology<br/>CanConnect · TraceRoute · Resolve"]
    RD["services/resourcediscovery<br/>one unified inventory view"]
    SV["server/<br/>SDK-compat wire handlers"]

    C --> T
    N --> T
    D --> T
    R --> RD
    R --> SV
```

- `features/topology` reads the compute, networking and DNS drivers to work out network reachability. See [topology.md](topology.md).
- `services/resourcediscovery` walks every driver a provider holds and returns one normalized inventory. It backs AWS Resource Explorer, Azure Resource Graph and GCP Cloud Asset. See [features.md](features.md#10-cross-service-resource-discovery).
- `server/` exposes drivers over HTTP in each cloud's native wire format. It uses a pluggable `Handler` registry, so each new service is a self-contained package. The billing/FinOps APIs also live here (`server/aws/{costexplorer,savingsplans,servicequotas}`, `server/azure/costmanagement`, `server/gcp/cloudbilling`), all served from the `services/cost`/`services/pricing` model. The shared `server/serverkit` assembly wraps each provider handler with optional middleware (`features/vcr` record/replay) and mounts the `features/timetravel` save/rewind/fork routes under the `/_cloudemu` admin plane. See [sdk-server.md](sdk-server.md).

## Provider factory and cross-service wiring

Each provider has a factory (`New()` in `providers/aws/aws.go`, etc.). It reads the `config.Option` values, creates every service mock with the shared options, wires up the cross-service dependencies, and returns a `Provider` struct whose services are public fields.

```go
aws := cloudemu.NewAWS(config.WithRegion("us-west-2"))
defer aws.Close()                       // tears down any wired real engines

aws.S3.CreateBucket(ctx, "my-bucket")
aws.EC2.RunInstances(ctx, instanceConfig, 1)
```

The main piece of wiring is auto-metrics. `SetMonitoring()` connects a service to its monitoring backend at construction time, so a launched VM pushes metrics into CloudWatch, Azure Monitor or Cloud Monitoring.

```go
p.EC2.SetMonitoring(p.CloudWatch)          // AWS
p.VirtualMachines.SetMonitoring(p.Monitor) // Azure
p.GCE.SetMonitoring(p.CloudMonitoring)     // GCP
```

On every provider, Compute, Storage, Database, Serverless, Message Queue, Cache, Logging, Notification, Container Registry and Event Bus push auto-metrics this way. Some services beyond these are wired too (on AWS, for example, RDS, Redshift, EKS and SageMaker). The factory files have the full list.

## Package map

| Package | Purpose |
|---------|---------|
| `config` | Functional options (`WithClock`/`WithRegion`/`WithAccountID`/`WithProjectID`/`WithLatency`, the `With<X>Engine` engine options), the `Clock` interface, and `FakeClock` for deterministic time |
| `errors` | Canonical error codes: `NotFound`, `AlreadyExists`, `InvalidArgument`, `FailedPrecondition`, `PermissionDenied`, `Throttled`, `Internal`, … |
| `internal/memstore` | Generic thread-safe `Store[V]`, the backing store for every mock |
| `internal/idgen` | ID generators: AWS ARNs, Azure resource IDs, GCP self-links, OCIDs |
| `statemachine` | Generic FSM for VM lifecycle transitions (pending → running → stopping → …) |
| `pagination` | Generic `Paginate[T]` with base64 page tokens |
| `features/{recorder,metrics,ratelimit,inject,chaos,topology,vcr,timetravel,quota}` | The cross-cutting behaviors and cross-service engines, including `vcr` (record/replay the wire protocol), `timetravel` (named state save/rewind/fork) and `quota` (per-service quota and increase-request registry) |
| `services/cost`, `services/pricing` | Cost modeling: a per-operation `cost.Tracker`, a resource-inventory `cost.Estimate`/commitment model, and the `services/pricing` rate tables that feed it |

The source tree follows the layers: `services/<svc>/` (portable API + `driver/`), `providers/<cloud>/<service>/` (mocks), `server/<cloud>/<service>/` (wire handlers), plus the `contrib/*` sibling modules. See [STRUCTURE.md](STRUCTURE.md) for the full layout, naming rules, and where new code goes.

## Concurrency and thread safety

Mocks get concurrent traffic: the wire server handles requests on many goroutines, and SDK/CLI callers fan out. `internal/memstore.Store[V]` only makes the map operations (`Get`/`Set`/`Delete`/`All`/…) atomic. When a store holds pointers (`Store[*fooData]`), the struct behind the pointer has no synchronization of its own. Two goroutines changing the same entity's fields, or one writing while another reads, is a data race.

For any entity stored as a pointer and changed after it is first put in the store:

- Give the stored struct its own `sync.Mutex` (or `RWMutex`) and hold it around every read and write of its mutable fields. See `providers/aws/sqs.queueData.mu` for an example. `providers/aws/ec2.instanceData.mu` does the same, and also updates the readable `State` field under the lock in step with the authoritative `statemachine.Machine` transition. Fully initialize an entity before you `Set` it into the store, so a concurrent reader never sees a half-written struct.
- Or make the change through `memstore.Store.Update(key, fn)`, which does the read-modify-write while holding the store lock.

Don't "update" shared state with `v, _ := store.Get(k); mutate(v); store.Set(k, v)`. Besides the field-level race, `Get` followed by `Set` loses updates: two callers read the same value, each changes its copy, and the second `Set` overwrites the first. The `-race` detector doesn't catch this, because there is no conflicting access to the same memory address, so CI won't flag it. Use `Update` or a per-entity lock.

Background work (API destination calls, webhook deliveries, Lambda drains, Live Tail sessions) runs on an `internal/lifecycle` `Pool` or `Group` that the service owns. Every goroutine gets that owner's context, and the service's `Close` cancels it and waits. A provider's `Close` finds those services with `lifecycle.Discover`, and serve calls it on the provider set it replaces on `/_cloudemu/reset`, on restore and on shutdown, so no work of the old state keeps running. A full delivery queue (10,000 jobs) drops the job and counts it the way the cloud reports a failed delivery.

CI has a `Race` job. On pull requests it runs a fast subset under `-race`, and the full `go test -race ./...` sweep runs nightly and on manual dispatch (#587).

## Fourth provider: OCI (in progress)

OCI (`providers/oci/`) has the same three-layer shape: a `memstore`-backed mock per service that implements the shared driver, plus a `server/oci/<service>/` handler. The foundation is in place: identity options, OCID generation in `internal/idgen/ocid.go`, `services/scope` compartment scoping, the `server/wire/ocirest` format, and the `server/oci/workrequest` async envelope. Services are added one PR at a time; see [oci-conventions.md](oci-conventions.md).

Until every service is in, OCI differs in two documented ways:

- The provider is only partly populated. `providers/oci.Provider` declares each service as a bare driver interface, so a service that hasn't been added yet is `nil` instead of a compile error. The generated [capability coverage](coverage/README.md) is the source of truth for what exists.
- Resource discovery has no OCI branch. The ARN/ID formatters in `services/resourcediscovery` fall through to a default for OCI, so discovery doesn't return native OCIDs yet. This will be filled in as services that produce discoverable resources are added.

## Open architecture issues

The architecture audit found the issues below. `internal/servetest` parses this table (`servetest.Issues()`), and the guards check every `Gap` and ratchet line against it, so keep one row per line, sorted by id.

- `Status` is `open` or `fixed`. Only the commit named in `Closed by` sets `fixed`; earlier commits of the same issue remove only their own gaps and ratchet lines.
- `GitHub` is `-` or `#N`. Agents always write `-`; the owner may add a number later.
- G1 and T1 stay open on purpose: G1 keeps `G1-def-server-rules` and T1 keeps `T1-def-keys-without-row` in [Deferrals](#deferrals). Closers of the partial issues D1, D2, H3 and J1 add their Deferrals rows in the same commit.

| Id | Status | GitHub | Closed by | Title |
|---|---|---|---|---|
| A1 | open | - | WS2-53 | No single rule for where data lives |
| A2 | open | - | WS2-36 | Data lost on restore, restart and rewind |
| A3 | open | - | WS2-37 | Counters restart after restore |
| A4 | open | - | WS2-38 | Cosmos TTL never expires after restore |
| A5 | open | - | WS2-36 | Databricks data shared by every workspace |
| A6 | open | - | WS2-43 | Uploads in progress dropped |
| A7 | open | - | WS2-40 | STS and GCP OAuth credentials die on restart |
| A8 | open | - | WS2-20 | Savings Plans per region |
| A9 | open | - | WS3-35 | Handler-held data missing from resource lists |
| A10 | open | - | WS4-26 | Store hands out shared pointers |
| A11 | open | - | WS1-P05 | Counters and locks survive reset |
| A12 | open | - | WS1-P15a | Kubernetes serving CA changes on every start |
| B1 | open | - | WS1-P18 | Bad state file silently replaced |
| B2 | open | - | WS1-P03a | Bad snapshots handled three ways |
| B3 | open | - | WS1-P12 | Snapshot not taken at one moment |
| B4 | open | - | WS1-P19 | Every save rewrites everything; reads save; gRPC writes missed |
| B5 | open | - | WS1-P16 | Save and restore build everything in memory |
| B6 | open | - | WS1-P08 | Snapshot names from Go field names |
| B7 | fixed | - | W0-05 | Docker image cannot write a /data volume |
| C1 | open | - | WS2-15 | Polling built four ways |
| D1 | open | - | WS3-31 | Gates wired differently per cloud; the Kubernetes and OCM listeners have no gates |
| D2 | open | - | WS3-33 | OCI, gRPC, ECR registry and Azure data planes ignore --enforce-auth |
| D3 | open | - | WS3-39 | Parent rules differ per cloud |
| D4 | open | - | WS3-41 | Azure api-version |
| E1 | open | - | WS3-21 | Catch-all handlers |
| E2 | fixed | - | CRIT-E2 | AWS query routed without the service |
| F1 | open | - | WS3-14 | Error mapping copied per handler |
| F2 | open | - | WS3-31 | AWS auth errors in one shape |
| F3 | open | - | WS1-P10 | Providers speak HTTP (statuses in errors, net/http, outbound clients) |
| G1 | open | - | - | Business rules, data and time in the server layer |
| G2 | open | - | WS1-P16 | Real clock outside the Server layer |
| H1 | open | - | WS4-03b | Interceptor features on neither path |
| H2 | open | - | WS4-08 | WithLatency does nothing |
| H3 | open | - | WS4-31 | Serve features per cloud |
| I1 | open | - | WS2-52 | Background jobs not stopped |
| I2 | open | - | WS4-14 | Lock held while calling another service |
| J1 | open | - | WS4-32 | Metrics grow forever |
| J2 | open | - | WS4-36 | Lists copy the whole store |
| T1 | open | - | - | Snapshot keys without a real-user round-trip row |

## Deferrals

Gaps left on purpose, each with the place in the code where it sits. `servetest.Deferrals()` parses this table.

- `Id` is `<issue>-def-<slug>`, or `def-<slug>` for an item that belongs to no issue.
- `Where` is one or more `path:line` that exist at the commit that writes the row.
- The commit that leaves a gap adds its row in the same commit, and the pull request description repeats the table.
- `GitHub` is `-` or `#N`. Agents do not file GitHub issues; the owner decides (OD-9).

| Id | Issue | What | Where | Why | Fix locus | GitHub |
|---|---|---|---|---|---|---|
| A1-def-azure-handler-state | A1 | Event Hubs and Synapse keep their state in the handler and register it with `providers/azure/handlerstate`, so it is saved with the Azure provider; the AWS and GCP A2 fixes moved state into a provider instead. These are the `azure/eventhub` and `azure/synapse` lines of `internal/archguard/testdata/wire_state_registry.txt` | server/azure/eventhub/persist.go:16, server/azure/synapse/persist.go:15 | PR 1 is the targeted A2 fix on the current code (owner decision 16); a provider for them needs the driver of WS2-17 and WS2-18, and a provider without one would add to `H1-def-driverless-providers` | WS2-17 and WS2-18 move the state into `providers/azure/{eventhub,synapse}` and delete both lines; WS2-46 deletes `handlerstate` | - |
| A5-def-databricks-handler-state | A5 | 12 Databricks data-plane handlers keep their state in the handler and register it with `providers/azure/handlerstate`. These are the 12 `azure/databricks/*` lines of `wire_state_registry.txt`, and `scim.Handler.groups` and `scim.Handler.users` in `server_state.txt` (fields that held the users and groups before; `ImportState` now writes them, so the guard sees them) | server/azure/databricks/dbfs/persist.go:21, server/azure/databricks/scim/persist.go:20, server/azure/databricks/wsfs/persist.go:19 | the state is shared by every workspace (A5); moving it means a workspace id on every Databricks driver method (OD-2), which is PR 2 work | WS2-30 to WS2-36 move each handler into the Databricks provider and delete its lines; WS2-46 deletes `handlerstate` | - |
| D2-def-aks-aad-token | D2 | AKS clusters take only the kubeconfig's static token, not Entra ID tokens from kubelogin | server/serverkit/serverkit.go:644, providers/azure/aks/aks.go:485 | no Azure adapter is registered in the Kubernetes stage; the static admin kubeconfig is what `az aks get-credentials --admin` returns | an Azure verifier registered in `kubeserver.Verifiers` from server/azure | - |
| D2-def-k8s-cloud-routes | D2 | In `serve` the `/k8s` routes of the AWS, Azure, GCP and OCI ports go through the cluster-token stage, but an in-process server built with `K8sAPI` and `EnforceAuth` (`awsserver.New`, `azureserver.New`, `gcpserver.New`) still gates them with that cloud's own gate | server/serverkit/serverkit.go:656, server/aws/aws.go:1347, server/azure/azure.go:1142, server/gcp/gcp.go:1270 | the cluster-token stage is assembled in serverkit, which the cloud servers do not import; the AWS authz matrix expects SigV4 on the in-process route | WS3-30 | - |
| D2-def-k8s-owner-old-snapshot | D2 | A cluster restored from a snapshot saved before clusters kept their owner has no owner, so under `--enforce-auth` an EKS or GKE cluster from it takes only its kubeconfig token, not `aws eks get-token` or GCP tokens, and answers anonymous requests 403 | providers/kubernetes/snapshot.go:299 | the data-plane snapshot did not record which control plane made a cluster | an `OnRestore` hook in providers/aws/eks, providers/gcp/gke and providers/azure/aks that calls `SetClusterOwner` for each cluster | - |
| D2-def-openshift-oauth-password | D2 | The OpenShift OAuth server takes any username and password and mints a token the cluster accepts | providers/kubernetes/openshift_oauth.go:326, server/kubernetes/authenticate.go:226 | there is no identity provider user store; `oc login -u kubeadmin` must keep working | providers/kubernetes OpenShift OAuth, with per-cluster htpasswd users | - |
| D4-def-eventhub-provider-namespace | D4 | `GET /subscriptions/{s}/providers/Microsoft.EventHub` answers `InvalidResourceNamespace`, so `az resource show --ids <event hub id>` fails | server/azure/providers/handler.go:264 | the providers handler knows only the namespaces in `h.byKey`, and Microsoft.EventHub is not one of them; the same on development b42c97ba, and PR 1 neither adds nor worsens it | WS3-41: the providers handler renders namespaces and api-versions from the spec catalog | - |
| F3-def-insights-codes | F3 | The Azure Monitor provider puts the ARM error codes `BadRequest` and `InvalidPayload` in its `CodedError`. A provider returns a cerrors code and a reason, never a wire name (contract section 1); the F3 line of `internal/archguard/testdata/provider_errors.txt` keys only the type | providers/azure/insights/errors.go:12, providers/azure/insights/errors.go:13, providers/azure/insights/errors.go:19 | Azure Monitor answers its validation errors with these codes, and PR 1 has no Azure error codec that maps a cerrors code and reason to them | WS3-10 (PR 2): the Azure codec maps `cerrors.InvalidArgument` with the reason to `BadRequest` or `InvalidPayload`; `CodedError` and its `provider_errors.txt` line go | - |
| F3-def-oci-objectstorage-codes | F3 | The OCI Object Storage provider puts the wire error names `BucketNotFound` and `ObjectNotFound` in its `ServiceError`, next to `BucketAlreadyExists`, `BucketNotEmpty`, `IfMatchFailed` and `IfNoneMatchFailed`, and returns them from its bucket and object lookups. A provider returns a cerrors code and a reason, never a wire name (contract section 1). The F3 line of `internal/archguard/testdata/provider_errors.txt` keys only the `ServiceError` type, so the guard does not count new codes or uses | providers/oci/objectstorage/errors.go:11, providers/oci/objectstorage/errors.go:12, providers/oci/objectstorage/errors.go:19, providers/oci/objectstorage/errors.go:34, providers/oci/objectstorage/errors.go:41 | OCI answers a missing bucket and a missing object with these codes (OCI API error reference), and PR 1 has no OCI error codec that maps a cerrors code and reason to them | WS3-10 (PR 2): the OCI codec maps `cerrors.NotFound` with a bucket or object reason to `BucketNotFound` or `ObjectNotFound`; `ServiceError` and its `provider_errors.txt` line go | - |
| G1-def-server-rules | G1 | Business rules, data and time still sit in the server layer: the `G1` lines of the ratchets (116 clock sites in `clock.txt`, 28 handler imports of provider types in `driver_import.txt`, 4 cross-service handler calls in `handler_calls.txt`, 21 state holders in `server_state.txt`, 2375 refusals and defaults written in handlers in `handler_rules.txt`) | internal/archguard/testdata/clock.txt:38, internal/archguard/testdata/driver_import.txt:1, internal/archguard/testdata/handler_calls.txt:2, internal/archguard/testdata/server_state.txt:61, internal/archguard/testdata/handler_rules.txt:1 | PR 1 adds the guards and freezes the count; moving each rule into its provider is PR 2 work (owner decision 16) | PR 2 moves each rule, value or clock call into its provider and deletes the line; the ratchets only shrink, so the count cannot grow | - |
| H1-def-driverless-providers | H1 | The handlers fixed for A2 call a concrete provider type with no `services/*/driver` interface, so recording, metrics, inject, chaos and latency do not cover AWS Reserved Instances, Savings Plans, Resource Explorer, GCP Filestore, Cloud Billing, Service Networking and Cloud Asset feeds, and library users get no typed API for them. `TestGuardServerImportsDriver` accepts a provider import; their imports are H1 debt lines of `TestGuardServerImportsNoProvider` (`internal/archguard/testdata/provider_import.txt`) | server/aws/ec2/handler.go:11, server/aws/savingsplans/handler.go:21, server/aws/resourceexplorer2/handler.go:27, server/gcp/filestore/handler.go:60, server/gcp/cloudbilling/handler.go:39, server/gcp/servicenetworking/handler.go:20, server/gcp/cloudasset/handler.go:16 | the A2 fix moved the state out of the server; before it these handlers had no driver either, and adding drivers is PR 2 work | WS2-20 to WS2-27 add each driver; `TestGuardEveryDriverCallIsIntercepted` and `TestGuardServerWiringPassesAPI` (WS4-02c) then fail any handler that calls a provider directly | - |
| I1-def-kinesis-subscription-after-reset | I1 | an open Kinesis `SubscribeToShard` stream keeps reading the replaced state after `/_cloudemu/reset` until its 5-minute lifetime ends | server/aws/kinesis/streaming_ops.go:106 | the push loop runs on the request in the handler, not on the provider, so the provider's `Close` cannot end it; the critical I1 fix covered the provider-owned workers | `providers/aws/kinesis`: own the subscription on a `lifecycle.Group`, as Live Tail does, so `Close` ends it | - |
| T1-def-keys-without-row | T1 | 157 of the 208 snapshot keys have no state row that writes them; they are listed with T1 in `cmd/cloudemu/testdata/snapshot_keys_without_row.txt` | `cmd/cloudemu/testdata/snapshot_keys_without_row.txt:1`, `cmd/cloudemu/state_roundtrip_test.go:45` | the baseline rows cover the services the persistence fixes touch; rows for the other keys are outside this PR | a state row per listed service in `cmd/cloudemu/state_roundtrip_<cloud>_test.go`, removing its line; `TestGuardStateRowsCoverSnapshotKeys` fails until the line goes | - |
| def-databricks-scim-me | - | The plan's `databricks-core` Terraform fixture (T12) is not committed: its apply fails because the databricks provider reads the workspace id from SCIM `/Me`, which answers 404 "unknown resource: Me" | server/azure/databricks/scim/scim.go:182 | the SCIM handler serves Users, Groups and ServicePrincipals only; serving the current user is new behaviour outside this PR | server/azure/databricks/scim: serve `GET /api/2.0/preview/scim/v2/Me` as the calling principal, then commit `contrib/terraform/fixtures/databricks-core` with its lifecycle row | - |
| def-kubectl-explain | - | `kubectl explain deployment` exits 1 with "GVR (apps/v1, Resource=deployments) not found in OpenAPI schema", so `TestCLI/CL2` has no explain sub-case | providers/kubernetes/openapi.go:167 | kubectl explain finds a kind through the GET operation of its item path in the group document, and `openAPIV3Doc` serves no paths; WS3-00 adds only test rows, and its rows must pass on the parent | `openAPIV3Doc`: a GET operation per served kind with `x-kubernetes-group-version-kind`, then the `CL2/explain-deployment` sub-case | - |
| def-lambda-layer-location | - | Lambda `GetLayerVersion` returns `Content.Location` as `https://cloudemu-mock/layers/<name>/<version>`, which no client can download; AWS returns a presigned URL valid for 10 minutes | server/aws/lambda/layers.go:89 | the same on development b42c97ba, and PR 1 neither adds nor worsens it; no PR 2 item serves the layer bytes over HTTP | server/aws/lambda: serve the layer bytes at a real path on the AWS listener (from `GetLayerVersionContent`, WS2-23) and return that URL | - |
| def-synapse-firewall-rules | - | Synapse IP firewall rules are not served: PUT and GET `.../Microsoft.Synapse/workspaces/{ws}/firewallRules/{rule}` answer 404 `InvalidResourceType` | server/azure/synapse/handler.go:99, server/azure/azure.go:766, server/azure/azure.go:1049 | the Synapse handler serves sqlPools, bigDataPools and integrationRuntimes only; the same on development b42c97ba, and PR 1 neither adds nor worsens it | the Synapse provider (WS2-18): firewall rules per workspace (create or update, get, list, delete, as the ARM reference documents), routed from `serveChild` | - |
| def-synapse-msi-sql-control | - | The plan's `azure-synapse` Terraform fixture (T05) is not committed: azurerm writes `workspaces/{name}/managedIdentitySqlControlSettings/default` on every workspace apply, and serve answers it with an unknown resource type | server/azure/synapse/handler.go:99 | the Synapse handler serves sqlPools, bigDataPools and integrationRuntimes only; the setting is new behaviour outside this PR | the Synapse provider (WS2-18): store `managedIdentitySqlControlSettings/default` per workspace (GET and PUT, as the ARM reference documents it), then commit `contrib/terraform/fixtures/azure-synapse` with its lifecycle row | - |

## Rules and guards

A guard is a Go test named `TestGuard<Name>` in the root module or in `contrib/terraform`. This table lists every guard, sorted by name. `TestGuardDocsNameEveryGuard` compares it with the code both ways, so a commit that adds a guard adds its row in the same commit.

Ratchet guards read a file in `internal/archguard/testdata/` (`TestGuardSnapshotCompleteness` reads `persist/testdata/completeness.txt`). Each line is `path<TAB>class<TAB>issue<TAB>note`, sorted, with a fifth field `<TAB>N` when its key holds N sites (N of 2 or more; one site has no fifth field). A `debt` or `lock` line names an open issue and the commit that removes it. Every other class has `-` and a reason: `allow`, `drift` (a file that predates a [STRUCTURE.md](STRUCTURE.md) rule, brought in line by its section 7), `stage` (the note names the function that runs a gate stage), and the classes a guard names for its own sites (`building-block`, `callback`, `covered`, `derived`, `interceptor`, `process`, `static`, `transient`). A new site, a new site in a listed key (its count grows), a missing line, a stale line and a count higher than the sites all fail; `-update` only removes lines and lowers counts. The ratchets only shrink: `TestGuardRatchetsOnlyShrink` fails a line of any class the base branch does not have, or a higher count, unless it replaces sites of the same class and issue that the change removed (a moved or renamed site; a line with issue `-` only within its file, so a fixed allow site does not pay for a new one elsewhere), so a new violation cannot pass by adding its own line, an allow line included, or by counting itself into a listed declaration. A guard whose row says "Owner-edited allow-list:" keeps lines of those classes for sites that are right as they are; a new one passes only once its row in [Owner-edited allow lines](#owner-edited-allow-lines) is on the base branch. The driver API golden is the opposite: it only grows.

| Guard | Rule | File | Added by |
|---|---|---|---|
| `TestGuardAWSQueryRoutesByService` | an AWS query request (an `Action` parameter) reaches the handler of the service its SigV4 credential scope names, whatever its `Action`, and an unsigned one the handler of the API its `Version` names; a scope or `Version` of a query API no handler serves gets the not-implemented answer | `server/aws/query_router_test.go` | CRIT-E2 |
| `TestGuardBucketSubresourcesNeverHitBucketCRUD` | no S3 bucket-level operation other than CreateBucket, DeleteBucket, ListObjects and ListObjectsV2 deletes an empty bucket, creates a missing one or answers a `ListBucketResult`. It reflects over every `*s3.Client` method named `DeleteBucket*`, `PutBucket*` or `GetBucket*`, or whose input names a bucket and no key, and sends each with a zero input and the bucket name, so a new SDK operation is covered without editing the test | `server/aws/s3/subresource_sdk_test.go` | WS4-27 |
| `TestGuardCLIEnvHasNoRealCloudSettings` | `servetest.CLIEnv` builds a real CLI's environment from scratch: no `AWS_*`, `AZURE_*`, `ARM_*`, `GOOGLE_*`, `OCI_*` or `CLOUDSDK_*` value from the parent, and always a private `CLOUDSDK_CONFIG` | `internal/servetest/servetest_test.go` | W0-03 |
| `TestGuardChangesClassifier` | the "Detect changes" step, run by bash on a pull request that changes one file: a change to `docs/compat/`, `docs/coverage/`, a `testdata` directory, `internal/servetest/runcheck/rows.txt`, `docs/architecture.md`, `AGENTS.md`, a `*.md` with a `docker run` line, a module the guards scan (`contrib/terraform`), a workflow or root code gives `root=true`; plain docs give `root=false` and no contrib module; a change to `contrib/testcontainers` alone runs only its job; a push runs everything | `internal/archguard/ci_changes_test.go` | W0-04 |
| `TestGuardClock` | no `time.Now` (also as a function value), `time.Since`, `time.Until` or `config.RealClock{}` in `server/**` (except `serverkit`, `serveflags`, `admin`), `providers/**`, `services/**`, `features/**` and `internal/**` (except test support); in `config` only the default `RealClock{}` of `NewOptions`; in `server/**` no `config.NewOptions` outside a func named `assemble`. Ratchet `testdata/clock.txt`, keyed `path:Func` | `internal/archguard/clock_test.go` | W0-06 |
| `TestGuardCloneStoresNoWriteThroughGet` | strict, no ratchet: on a store of a type listed in `internal/clonegen/types.txt`, a variable bound from `Get` is never the root of a write, in the function or in a same-package function or method it is passed to (or called on). Update, UpdateOrDelete and Mutate hand such a store a clone, so a write through Get lands on a record the next clone writer replaces and is lost | `internal/archguard/memstore_get_test.go` | WS4-20 |
| `TestGuardDockerfileDataDir` | the runtime stage of the root `Dockerfile` creates `/data` owned by the user the image runs as (the last `USER`, or 65532 for a `distroless/*:nonroot` base with no `USER`) through `COPY --chown` or `install -d -o`, and the file has no `VOLUME` instruction | `internal/archguard/dockerfile_test.go` | W0-05 |
| `TestGuardDocsNameEveryGuard` | this table lists every `TestGuard<Name>` of the root module and `contrib/terraform` with its file, both ways, sorted; every guard the "Rules this PR enforces" list names exists; `AGENTS.md` links this document; every ratchet `allow` line has a reason | `internal/archguard/contract_test.go` | W0-03 |
| `TestGuardDocumentedDockerCommands` | every `docker run` command a Markdown file of the repository shows for the cloudemu image (`README.md`, `docs/**/*.md`, `contrib/server/README.md` and any other) (`ghcr.io/stackshy/cloudemu` or `cloudemu/cloudemu`, any tag) is a line of `cmd/cloudemu/testdata/docker_commands.txt` (published ports, `--rm`, `-d`, `-i`, `-t`, `--name` and `--platform` aside), a command for the plain image a `both` line; `TestDockerDocumentedCommands` in `cmd/cloudemu` reads the table and starts its commands, checks that each engine a command selects shows real in the MODE banner, and runs a command with `--entrypoint` to its end and checks what it changed | `internal/archguard/docker_commands_test.go` | CRIT-DKR.t |
| `TestGuardDriverMethodsOnlyGrow` | every method and embedded interface of an exported interface in `services/*/driver` is a line of `testdata/driver_api.golden` with its parameter and result types; a golden line the code no longer matches fails unless `testdata/driver_api_breaks.txt` lists it with the owner decision and the commit; `-update` adds new methods and drops only listed breaks | `internal/archguard/driver_api_test.go` | W0-07 |
| `TestGuardEnginesImageRows` | the engines image runs the same persistence and `--enforce-auth` rows as the plain image: `TestServeEnginesImage` in `cmd/cloudemu` calls `servetest.RunOn` on `servetest.ImageEngines` and runs the volume restart, the `--persist` policy rows and the `--enforce-auth` rows with `servetest.WithImage(servetest.ImageEngines)`; every Real-user leg downloads and loads the engines image and names it in `CLOUDEMU_ENGINES_IMAGE` (`TestGuardRealUserLegs`) | `internal/archguard/docker_commands_test.go` | W0-14 |
| `TestGuardEveryFixtureRuns` | every directory under `contrib/terraform/fixtures/` is a row of `TestTerraformLifecycle`, or a special fixture another test runs; rows name an existing directory, valid backends (in-process only for AWS rows without serve flags) and steps, and gaps only on steps they run; each backend of a row runs in exactly one leg of the `Terraform (<leg>)` matrix in `ci.yml` (`<cloud>`, or `<cloud>-<backend>` for a cloud split by backend); every matrix leg runs a row; the fixture each Real-user leg runs on the image (`<leg>) fixture=<row> ;;` in `ci.yml`) is a row of that leg with the `serve` backend; no test of the package calls `Skip`, `Skipf` or `SkipNow` except through `servetest` (`SkipOtherLeg`, `ToolUnusable`, `RequireTool`), so every skip carries a marker the CI step checks | `contrib/terraform/lifecycle_test.go` | W0-15 |
| `TestGuardEveryListenerEnforcesAuth` | under `--enforce-auth`, every listener serve writes in its endpoints file refuses an unauthenticated write: 401 or 403 in that listener's own error format, or gRPC `Unauthenticated`; a listener with no probe fails. `cmd/cloudemu/testdata/listener_auth.txt` lists the listeners that accept the write today (`listener<TAB>issue<TAB>owner<TAB>symptom`); each runs as a known gap of its open issue, and the fix removes its line | `cmd/cloudemu/enforce_auth_test.go` | W0-11 |
| `TestGuardEveryListenerRunsEveryStage` | every listener serve can start (a `servetest.Cloud` constant) has a line in `testdata/gate_stages.txt` for each gate stage of contract 1 (authenticate, scope, authorize, parent, lock, audit), keyed `<listener>:<stage>`: a `stage` line names the function that runs it (`<dir>.<Func>` or `<dir>.<Type>.<Method>`), declared in a non-test file of that package and used there outside its own declaration; a missing stage is a debt line. Owner-edited allow-list: `stage`. | `internal/archguard/gate_stages_test.go` | W0-06 |
| `TestGuardEveryModuleChecked` | the Tidy step, run by bash with a fake `go` in a copy of the module layout, runs `go mod tidy` in the root and every `contrib/*` module and fails when tidy changes any `go.mod` or `go.sum`; every contrib module has a job, checked out with `fetch-depth: 0`, whose steps (with no condition but matrix legs) build and vet it, lints it with `golangci-lint --new-from-rev` and tests it with `go test -count=1`; `contrib/realengine` and `contrib/dockerengine` run every test through runcheck (`contrib-<module>/all`) | `internal/archguard/ci_modules_test.go` | W0-04 |
| `TestGuardEveryPersistStrategyRestarts` | every save strategy in serverkit's validation switch on `cfg.PersistStrategy` is the argument of a `WithPersist` call in a restart row (`cmd/cloudemu/persist_restart_test.go`) or in the round-trip runner (`internal/servetest/roundtrip.go`), and `--persist-metadata-only` has a restart row | `cmd/cloudemu/persist_restart_test.go` | W0-08 |
| `TestGuardGatesFailClosed` | the "Test", "Real-user (Docker)" and "Contrib (terraform)" gates run on `${{ !cancelled() }}`, need the classifier and their legs, read only the classifier outputs their jobs skip on, and have only plain run steps; "Test" also needs Build, Race, Tidy, Generate, Compat matrix, Structure and Ratchets, each of which runs always or skips only on the legs' output, and Contrib (server), Contrib (realengine), Contrib (dockerengine) and Contrib (testcontainers), each of which runs always or skips only on its own module output. Run by bash for every result of each job, alone and all at once, and of the classifier and every value of the job's output (the other outputs set to the opposite), each gate passes only when every job it needs succeeded, or was skipped on a successful classifier run that said `false` for that job's output | `internal/archguard/ci_gates_test.go` | W0-04 |
| `TestGuardGeneratedFilesFresh` | the Generate job runs on every change to the root module, and its step, run by bash with a fake `go generate`, runs `go generate ./...` and fails when it modifies a committed file or writes a new one | `internal/archguard/ci_generate_test.go` | W0-04 |
| `TestGuardGoroutines` | every `go` statement, `time.AfterFunc` and `.Go` call (`sync.WaitGroup`, `errgroup`) in `server/**` (except the gRPC transport `server/grpc/grpc.go`), `providers/**`, `services/**`, `features/**` and `internal/**` (except test support) has a line. Ratchet `testdata/goroutine.txt` | `internal/archguard/goroutine_test.go` | W0-06 |
| `TestGuardHandlersCallNoOtherService` | (a) a struct in `server/**` holds driver interfaces of at most one `services/*/driver` package, unless an `allow` line names one cloud API; (b) no `.Handlers()` call outside `server/server.go`. Ratchet `testdata/handler_calls.txt`. Owner-edited allow-list: `allow`. | `internal/archguard/handler_calls_test.go` | W0-06 |
| `TestGuardHandlersRunNoGateStage` | in a handler package under `server/{aws,azure,gcp,oci,openshift}/<svc>` or `server/grpc/<svc>`, no declaration uses `http.StatusUnauthorized` or `http.StatusForbidden` or passes 401 or 403 to a call, reads the `Authorization`, `X-Amz-Security-Token` or `X-Amz-Signature` value other than to route on the credential scope (`CredentialScopeService`), names a lock or compartment checker, or records an audit event (`RecordEvent`, `RecordActivityLogEvent`): the gates run those stages once per listener. Ratchet `testdata/handler_gate_stages.txt`, keyed `path:Func` | `internal/archguard/gate_stages_test.go` | W0-06 |
| `TestGuardHandlersWriteNoRules` | in a handler package under `server/{aws,azure,gcp,oci,openshift}/<svc>` or `server/grpc/<svc>`, no code writes a rule of the service: (a) it creates an error with an invalid-argument, not-found, already-exists, failed-precondition or quota meaning (a `cerrors` or gRPC code, HTTP 400, 404, 409, 412, 413 or 422, a wire code such as `ValidationException`, an error type, a new plain error, the text a `validate...` or `check...` function returns); (b) it gives an unset value a constant default (assigned, returned, or set first and overridden). Translation does not count: a failed decode (a negative page token or size in a decoding function included), an error or a stored failure the driver returned, a parser's syntax error, an operation group the driver lacks, and the answer to an unknown route, method or operation. The condition decides, never the wording of the message. A helper or closure that always makes such an error, or makes it when an argument is wrong (`requireField(w, name, value)`), counts at every call. Not seen: a helper that also returns the decoded value, or reads the state of the handler, counts only inside, a default in a struct literal, a 404 for a path value such as a location that is not `global`, and a new rule that replaces an old one in the same package. Move the rule into `providers/<cloud>/<svc>`. Ratchet `testdata/handler_rules.txt`, keyed by package directory, so moving code between the files of a package changes nothing. When two pull requests each remove a site of one package, both may lower the count to the same number: whoever merges the second one runs `go test -run . ./internal/archguard -update` on the merged code | `internal/archguard/handler_rules_test.go` | DR-guard-handler-growth |
| `TestGuardInterceptorsOncePerDriver` | the interceptors run once per driver, in the portable wrapper `services/<svc>`: outside `features/` and those wrappers no non-test file imports `features/{chaos,inject,metrics,ratelimit,recorder}` (no handler, gate, provider or server process holds an injector, recorder, limiter or collector or runs its own fault check), and no declaration reads a `Latency` setting and waits on it. Ratchet `testdata/interceptors.txt`, keyed `path:import <pkg>` or `path:Func` | `internal/archguard/interceptors_test.go` | W0-06 |
| `TestGuardKnownIssueIDs` | every `servetest.Gap` literal, every `debt` or `lock` ratchet line and every line of `cmd/cloudemu/testdata/listener_auth.txt` and `server/serverkit/testdata/catch_all.txt` names an `open` issue of the table above; every Deferrals row names an issue that exists | `internal/archguard/issue_ids_test.go` | W0-03 |
| `TestGuardLeanBuildsHaveNoTestSupport` | the lean binary, the root package and `contrib/server` link none of `internal/servetest`, `internal/sdkconfig`, `internal/compat`, `internal/drivertest`, `internal/archguard` | `cmd/cloudemu/lean_deps_test.go` | W0-03 |
| `TestGuardNoCatchAllAWS` | every handler of the AWS port, built as serve builds it, is asked on its own whether it claims a request signed for a service that does not exist (JSON 1.0 and 1.1 with an unknown `X-Amz-Target`, a query action, REST paths); none may, so the port answers it not-implemented. `server/serverkit/testdata/catch_all.txt` lists today's claims (`<cloud>/<probe>/<handler><TAB>issue<TAB>owner<TAB>why`), and a listed claim that stops fails until its line goes | `server/serverkit/catch_all_test.go` | W0-06 |
| `TestGuardNoCatchAllAzure` | the same for the Azure dispatcher: an ARM path of a resource provider namespace that does not exist (resource group, subscription and tenant level), an unknown root path and an unknown host | `server/azure/catch_all_test.go` | W0-06 |
| `TestGuardNoCatchAllGCP` | the same for the GCP server: a location, project and global collection no API serves and an API path that does not exist | `server/gcp/catch_all_test.go` | W0-06 |
| `TestGuardNoCatchAllOCI` | the same for the OCI server: an unknown collection under a known and an unknown API version and an unknown root path | `server/oci/catch_all_test.go` | W0-06 |
| `TestGuardNoServiceCallUnderLock` | in `providers/**`, between a top-level `Lock` or `RLock` (of the receiver or of a value the method holds) and its `Unlock`, no call on a receiver field typed as a `services/*/driver` interface, and no call of a method of the same receiver that makes one. Ratchet `testdata/lock_call.txt`, keyed `path:Type.Method` | `internal/archguard/lock_call_test.go` | W0-07 |
| `TestGuardNoWriteThroughGet` | in `providers/**` and `services/**`, a variable bound from `Get` on a `memstore.Store` of pointers is never the root of an assignment, `++`, `--`, `delete` or `clear`. Ratchet `testdata/memstore_get.txt`, keyed `path:Func` | `internal/archguard/memstore_get_test.go` | W0-07 |
| `TestGuardOneErrorMapperPerCodec` | outside `server/wire/**`, no map literal keyed by a `cerrors` code, no switch with a `cerrors` code case and no chain of two or more `cerrors.Is`/`cerrors.Is<Code>` checks in `server/**`. Ratchet `testdata/error_mapper.txt` | `internal/archguard/error_mapper_test.go` | W0-06 |
| `TestGuardOneServeLauncher` | tests start serve only through `servetest.Start`: no `"serve"` as the first element of a `[]string` literal or the first argument after the binary in `exec.Command`/`exec.CommandContext` (except `internal/servetest`, `contrib/testcontainers`, `contrib/server`) | `internal/archguard/launcher_test.go` | W0-03 |
| `TestGuardOperationStores` | outside `providers/operations`, no struct field or package variable is a map or `memstore.Store` of a type named `*Operation`, `*Op`, `*WorkRequest` (and the record names), and no struct field named `ops`, `operations`, `workRequests` or ending in `Ops` holds one; no `server/**` file names `opdriver.Recorder` or `opdriver.Start`. Ratchet `testdata/operation_store.txt` | `internal/archguard/operation_test.go` | W0-07 |
| `TestGuardOutboundOnlyThroughOutbound` | no `http.Client{}`, `http.Transport{}`, `http.DefaultClient`, `http.DefaultTransport`, `http.Get` or `http.Post` outside `internal/outbound` in `providers/**`, `services/**`, `server/**`, `features/**` and `internal/**`. Ratchet `testdata/outbound.txt` | `internal/archguard/outbound_test.go` | W0-06 |
| `TestGuardPackageState` | no package variable in non-test code holds process-wide state: an atomic, `sync.Map`, mutex, `sync.Pool` or channel, a variable written outside `init` and its declaration, or a `sync.Once` value computed from `crypto/rand`, `time.Now` or `idgen`. Ratchet `testdata/package_state.txt`, keyed `path:name` | `internal/archguard/package_state_test.go` | W0-07 |
| `TestGuardProviderErrorsCarryNoHTTPStatus` | no `http.Status*` and no int literal from 400 to 599 in a provider error literal (a type named `*Err*`) or passed to an error constructor (a call named `*err*`); in `providers/**` and `services/*/driver` no error type (a struct whose package gives it `Error() string`) has an int field named like `status` or a string field named like `code` or `exception` that carries an HTTP status or a wire error name. Ratchet `testdata/provider_errors.txt`; every exported `Code<X>` string constant of a file with an F3 line is named in backticks by an F3 row of [Deferrals](#deferrals) that cites the file | `internal/archguard/provider_errors_test.go` | W0-06 |
| `TestGuardProvidersCloseWorkers` | every service of the AWS, Azure, GCP and OCI providers that holds a `lifecycle.Group` or `lifecycle.Pool` implements `io.Closer` and is closed by its provider's `Close` (found by `lifecycle.Discover`); closing twice is safe | `providers/lifecycle_test.go` | CRIT-I1 |
| `TestGuardProvidersSpeakNoHTTP` | no non-test file under `providers/` or `services/` imports `net/http` or a package under it; product HTTP data planes (API Gateway invoke, SageMaker runtime) are `allow`. Ratchet `testdata/provider_http.txt`, keyed by file. Owner-edited allow-list: `allow`. | `internal/archguard/provider_http_test.go` | W0-06 |
| `TestGuardRaceOnChangedPackages` | the Race step, run by bash with a fake `go` on a pull request that changes a package, a root-level file, a package of a contrib module, a contrib directory without a `go.mod` and a `testdata` file, runs `go test -race -count=1` on the changed root-module packages and `go -C contrib/<module> test -race -count=1 -skip '^TestTerraformLifecycle$'` on the changed packages of each contrib module, and leaves `testdata` and directories without a `go.mod` out; on `schedule` and `workflow_dispatch` it runs `go test -race -count=1 -timeout 40m ./...` | `internal/archguard/ci_race_test.go` | W0-04 |
| `TestGuardRatchetsOnlyShrink` | compared with the revision in `CLOUDEMU_RATCHET_BASE` (the Ratchets CI job sets the pull request's base branch), no ratchet file gains a line of any class, allow lines included, or a higher site count: every `internal/archguard/testdata/*.txt` but `driver_api_breaks.txt`, `persist/testdata/completeness.txt`, `cmd/cloudemu/testdata/snapshot_keys_without_row.txt`, `cmd/cloudemu/testdata/listener_auth.txt` and `server/serverkit/testdata/catch_all.txt`. New sites pass only in place of removed sites of the same class and issue (a moved or renamed site; for a line with issue `-` only in the same file: the path of a `path:Func` key, the package of a `<dir>.<Type>.<field>` key), or as a line of a guard's owner-edited allow-list whose row in [Owner-edited allow lines](#owner-edited-allow-lines) the base revision of this document has; files the base does not have are not limited. Unset, it skips | `internal/archguard/ratchet_test.go` | W0-06 |
| `TestGuardRealUserLegs` | the `Real-user (<leg>)` matrix in `ci.yml` equals `servetest.Legs()`. Every `go test` step of the Real-user, Terraform and nightly jobs runs under the default shell (`bash -e`) and `set -o pipefail` one `go test -json ... \| tee "$RUNNER_TEMP/<file>.json" > /dev/null` line and then, as a line of its own, `go -C "$GITHUB_WORKSPACE" run ./internal/servetest/runcheck -rows "<step>/$CLOUDEMU_LEG" "$RUNNER_TEMP/<file>.json"`, with no `\|\|`, `!`, `set +e`, `set +o`, `exit 0` or `trap` that lets a failure pass; runcheck fails the step on a failed test, on any skip but `other-leg` and `other-mode`, and on fewer passed rows than `internal/servetest/runcheck/rows.txt` lists for the step and leg, and every step and leg has a line there and every line a step. Each leg has one binary and one image step over every test of `./cmd/cloudemu ./internal/servetest` (no `-run`, `-skip` or `-short`), one step that runs the leg's Terraform fixtures on the image (aws `core-services`, azure `azure-core`, gcp `gcp-core`, other `k8s-core` and `oci-core`); the other leg alone has one `contrib/server` engine step, which sets no `CLOUDEMU_BIN` because its rows start the app in process, and one step that runs `go test -tags kubectl` on `./providers/kubernetes` with `CLOUDEMU_REQUIRE_TOOLS=kubectl,oc`; the "Real-user (Docker)" gate needs the matrix; the Test job sets `CLOUDEMU_SERVE=guards`; servetest skips only through its fixed markers, and a test in `cmd/cloudemu` only through servetest (no bare `Skip`, `Skipf` or `SkipNow`); the "Contrib (terraform)" gate needs the `Terraform (<leg>)` matrix, whose legs cover `aws`, `azure`, `gcp`, `k8s` and `oci` (a cloud may be split by backend as `<cloud>-<backend>`), need the Build job, set `CLOUDEMU_REQUIRE_TOOLS=tofu` and `CLOUDEMU_TF_LEG=${{ matrix.leg }}` and check their rows as `terraform/$CLOUDEMU_TF_LEG`; the workflow runs on `schedule` and `workflow_dispatch`, where `Real-user nightly (<leg>)` runs over `servetest.Legs()` with `CLOUDEMU_SCALE=1`: one whole-package binary step, one image step with `CLOUDEMU_DOCKER_MODES=all` and one `TestServeLoad` step on a race-built serve (`CLOUDEMU_SERVE_RACE=1`, no `CLOUDEMU_BIN`), and Race runs `go test -race -count=1 -timeout 40m ./...` with `CLOUDEMU_SERVE=guards`; the image job also builds `contrib/server/Dockerfile` with `cache-from: type=gha,scope=engines`, every image step (Real-user and nightly) sets `CLOUDEMU_ENGINES_IMAGE`, and "Detect changes" counts `contrib/server`, `contrib/realengine`, `contrib/dockerengine`, and any Markdown file with a `docker run` line (one `*.md` arm), as root; every job that runs `go test -json` has an `if: failure()` step that prints the failed tests with `jq` and an upload step with `if: always()` that keeps every JSON file it writes; no workflow, job or step sets `defaults` or `shell`; every job runs always, on a classifier output or nightly, and no step that runs a check has a condition but matrix legs; every `golangci-lint` install fetches the install script of one exact release and installs that release (`.../golangci-lint/vX.Y.Z/install.sh ... vX.Y.Z`), the same in every job, under `set -o pipefail` with `curl --retry 5 --retry-all-errors` in a `for attempt in` loop that retries the install; the Ratchets job runs `TestGuardRatchetsOnlyShrink` and `TestGuardRowFloorsOnlyRise` on every event with `CLOUDEMU_RATCHET_BASE` set and `fetch-depth: 0`; no job or step has `continue-on-error` or ends a command with `\|\| echo`, `\|\| true` or `\|\| :`, and every `golangci-lint` step runs with `--new-from-rev` | `internal/archguard/ci_legs_test.go` | W0-04 |
| `TestGuardRealUserRowsRunInCI` | a test that calls `servetest.Start`, `StartExpectExit`, `StartDockerCommand`, `Run`, `Heavy`, `SkipOtherLeg` or `RequireTool`, directly or through a function of its package, is run by a runcheck step of `ci.yml`: one whose packages include its own, whose `-tags` satisfy its build constraint and whose `-run` selects it. A `Start` with `servetest.InTestJob()` runs in the Test job and is exempt | `internal/archguard/realuser_packages_test.go` | W0-04 |
| `TestGuardRowFloorsOnlyRise` | compared with the revision in `CLOUDEMU_RATCHET_BASE`, every step and leg of `internal/servetest/runcheck/rows.txt` is still listed, with the same or a higher minimum. Unset, it skips | `internal/archguard/rowfloors_test.go` | W0-04 |
| `TestGuardServerImportsDriver` | every package under `server/{aws,azure,gcp,oci,openshift}` and `server/grpc` imports a `services/*/driver` or `providers/**` package, or has a line (codec helpers are `allow`). Ratchet `testdata/driver_import.txt`, keyed by package directory. Owner-edited allow-list: `allow`. | `internal/archguard/driver_import_test.go` | W0-06 |
| `TestGuardServerImportsNoProvider` | no non-test file under `server/{aws,azure,gcp,oci,openshift}`, `server/grpc` or `server/kubernetes` imports a `providers/**` package or type-asserts to one of its types (a type assertion or a type switch case); handlers call a `services/*/driver` interface or a portable wrapper. The cloud's root package may import its own `providers/<cloud>` to read the driver set. Ratchet `testdata/provider_import.txt`, keyed `path:import <pkg>` or `path:Func` | `internal/archguard/provider_import_test.go` | W0-06 |
| `TestGuardServerState` | in `cmd/**`, `server/**`, `services/**`, `features/**` and `internal/**` (except test support), no state holder: a struct with a lock, store, atomic, `sync.Map` or channel field, a constructor-reachable struct whose methods write its fields, an escaping closure that writes captured state, or a call in `server/**` of a `features/**` or `internal/**` constructor that returns a holder. Ratchet `testdata/server_state.txt`, keyed `<dir>.<Type>.<field>`, `path:Func:<var>` or `path:Func:<pkg>.<ctor>`. Owner-edited allow-list: `building-block`, `interceptor`, `process`, `static`. | `internal/archguard/server_state_test.go` | W0-07 |
| `TestGuardServerStoredFields` | a type that state outside the providers stores gains no field: for every `debt` or `lock` line of the `TestGuardServerState` ratchet it counts the fields of each struct type reachable from the listed field (maps, slices, pointers, stores, named types, struct fields), also in another package under `server/`. Move the state into `providers/<cloud>/<svc>`. Ratchet `testdata/server_stored_fields.txt`, keyed `<dir>.<Type>` | `internal/archguard/server_stored_fields_test.go` | DR-guard-handler-growth |
| `TestGuardShardsCoverEveryPackage` | the Test matrix lists the shards `1..n`, and its vet and test step, run by bash for every shard with the `strategy.job-index` and `strategy.job-total` GitHub gives it, vets and tests every package of `go list ./...` in exactly one shard; every `go test` command in `ci.yml` has `-count=1` | `internal/archguard/ci_shards_test.go` | W0-04 |
| `TestGuardSnapshotCompleteness` | every exported field of the AWS, Azure, GCP and OCI providers (interface fields resolved to their value), the OCM mock and the Kubernetes API server that holds state within four struct hops (a memstore, `sync.Map`, atomic, or a struct with a mutex plus a map or slice) is `Snapshottable`; `guardExclude` stays empty. Ratchet `persist/testdata/completeness.txt` | `persist/completeness_test.go` | W0-07 |
| `TestGuardSnapshotCoverage` | every state field of a provider type with `Snapshot` and `Restore`, and every unexported state field of a package struct a saved field holds, is read in the `Snapshot` call graph (every `MarshalJSON` of the package included) or has a line: `transient`, `derived` (names the Restore function), `static`, `callback`, `covered` or `debt`. Ratchet `testdata/snapshot_coverage.txt`, keyed `<dir>.<Type>.<field>`. Owner-edited allow-list: `callback`, `covered`, `derived`, `static`, `transient`. | `internal/archguard/snapshot_coverage_test.go` | W0-07 |
| `TestGuardSnapshotKeys` | the snapshot section names (`aws/<service>` for global services and OCM, `aws@<region>/<service>`, `azure/<service>`, `gcp/<service>`, `oci/<service>`, `kubernetes`) equal `persist/testdata/snapshot_keys.golden`; `-update` rewrites it | `persist/snapshot_keys_test.go` | W0-07 |
| `TestGuardStateRowsCoverSnapshotKeys` | per leg, the admin-restore instances of the state rows run every `Create`; a snapshot key of the leg (`persist/testdata/snapshot_keys.golden`) whose segment did not change is listed with T1 in `cmd/cloudemu/testdata/snapshot_keys_without_row.txt`, and a listed key that changed fails ("remove it"), so the list only shrinks. Runs in the Real-user legs | `cmd/cloudemu/state_roundtrip_test.go` | W0-10 |
| `TestGuardStoredTypesClone` | every type listed in `internal/clonegen/types.txt` is a `memstore.Cloner`: its package declares `func (x T) Clone() T`, or `func (x *T) Clone() *T` for a `*T` line. `go generate ./...` writes the method into `clone_gen.go` next to the type, and `internal/clonegen`'s golden test fails on a stale file | `internal/archguard/stored_clone_test.go` | WS4-20 |
| `TestGuardStructure` | (a) no directory under `providers/<cloud>` or `server/<cloud>` (aws, azure, gcp, oci, openshift) repeats the cloud as a prefix; (b) a directory directly under `providers/` is a cloud, `kubernetes` or `operations`, under `server/` a cloud, `kubernetes`, `admin`, `authctx`, `grpc`, `serveflags`, `serverkit` or `wire`; (c) the tracked top-level directories are the contract's list; (d) no file at a moved package path (`services/kubernetes`); (e) no file named `misc` or `common` or starting with `e2e_` or `audit_` (contract 2.5), drift ratchet `testdata/file_names.txt`; (f) every non-test provider file under `providers/<cloud>/<service>/` (driver packages, `<service>.go`, `clone.go` and `tags.go` aside) has a same-named non-test file under `server/<cloud>/` (STRUCTURE.md section 3), drift ratchet `testdata/same_file_name.txt` | `internal/archguard/structure_test.go` | W0-06 |
| `TestGuardWireStateRegistries` | no side door puts handler state into a snapshot: no `persistHandlerState` registration or declaration, no function that takes a `handlerstate.Persister`, no `AttachWireState` or `RegisterAdminState` call. Ratchet `testdata/wire_state_registry.txt` | `internal/archguard/wire_state_registry_test.go` | W0-07 |
| `TestGuardWiringParityAWS` | every cross-service `Set<X>` injector an AWS mock exposes is called by `providers/aws` `New()`, or is a listed exemption | `providers/wiring_parity_test.go` | W0-06 |
| `TestGuardWiringParityAzure` | the same for `providers/azure` `New()` | `providers/wiring_parity_test.go` | W0-06 |
| `TestGuardWiringParityGCP` | the same for `providers/gcp` `New()` | `providers/wiring_parity_test.go` | W0-06 |
| `TestGuardWiringParityOCI` | the same for `providers/oci` `New()`, whose fields are driver interfaces holding the mocks | `providers/wiring_parity_test.go` | W0-06 |

## Owner-edited allow lines

A new line of a guard's owner-edited allow-list (its row in [Rules and guards](#rules-and-guards) says "Owner-edited allow-list:" and names the classes) passes `TestGuardRatchetsOnlyShrink` only with a row here: the ratchet file, the line's key and class, and the owner decision that allows it. The guard reads this table from the base branch, so a row counts only once it is merged, and a pull request cannot approve its own line. Only the owner adds rows; agents write the ratchet line and ask. `TestOwnerAllowListsDocumented` checks that every row names a line of that class in that file.

| File | Key | Class | Owner decision |
|---|---|---|---|
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/armdeployments/driver.Deployments.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/compute/driver.AzureResourceGroupPurger.PurgeComputeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.AllClusterLibraryStatuses(context.Context) ([]ClusterLibraryStatuses, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.CancelAllRuns(context.Context, int64) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.CancelRun(context.Context, int64) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ClusterLibraryStatuses(context.Context, string) ([]LibraryStatus, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.CreateCluster(context.Context, ClusterConfig) (*Cluster, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.CreateClusterPolicy(context.Context, ClusterPolicyConfig) (*ClusterPolicy, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.CreateInstancePool(context.Context, InstancePoolConfig) (*InstancePool, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.CreateJob(context.Context, JobConfig) (int64, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.DeleteCluster(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.DeleteClusterPolicy(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.DeleteInstancePool(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.DeleteJob(context.Context, int64) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.DeleteRun(context.Context, int64) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.EditCluster(context.Context, string, ClusterConfig) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.EditClusterPolicy(context.Context, string, ClusterPolicyConfig) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.EditInstancePool(context.Context, string, InstancePoolConfig) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetCluster(context.Context, string) (*Cluster, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetClusterPolicy(context.Context, string) (*ClusterPolicy, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetInstancePool(context.Context, string) (*InstancePool, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetJob(context.Context, int64) (*Job, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetPermissions(context.Context, string, string) (*ObjectPermissions, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetRun(context.Context, int64) (*Run, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.GetRunOutput(context.Context, int64) (*RunOutput, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.InstallLibraries(context.Context, string, []LibrarySpec) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListClusterPolicies(context.Context) ([]ClusterPolicy, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListClusters(context.Context) ([]Cluster, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListInstancePools(context.Context) ([]InstancePool, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListJobs(context.Context) ([]Job, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListNodeTypes(context.Context) ([]NodeType, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListRuns(context.Context, int64) ([]Run, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListSparkVersions(context.Context) ([]SparkVersion, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ListZones(context.Context) ([]string, string, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.PermanentDeleteCluster(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.PinCluster(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.RepairRun(context.Context, int64) (int64, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ResetJob(context.Context, int64, JobConfig) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.ResizeCluster(context.Context, string, int32, int32, int32) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.RestartCluster(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.RunJobNow(context.Context, int64) (int64, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.SetPermissions(context.Context, string, string, []AccessControl) (*ObjectPermissions, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.StartCluster(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.SubmitRun(context.Context, string) (int64, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.UninstallLibraries(context.Context, string, []LibrarySpec) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.UnpinCluster(context.Context, string) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.UpdateJob(context.Context, int64, JobConfig) error` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/databricks/driver.DataPlane.UpdatePermissions(context.Context, string, string, []AccessControl) (*ObjectPermissions, error)` | break | #2064, for #2082: OD-2: workspace id |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/devcenter/driver.DevCenters.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/digitaltwins/driver.DigitalTwins.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/elasticsan/driver.ElasticSans.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/eventbus/driver.EventGrid.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/eventhub/driver.Namespaces.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/healthcareapis/driver.HealthcareAPIs.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/iam/driver.AzureRoleAssignments.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/insights/driver.Resources.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/insightscomponents/driver.Components.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/iothub/driver.IoTHubs.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/kusto/driver.Clusters.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/loadtesting/driver.LoadTests.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/logging/driver.AzureLogging.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/logic/driver.Workflows.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/managedgrafana/driver.ManagedGrafana.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/managedidentity/driver.ManagedIdentities.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/managedlustre/driver.ManagedLustre.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/messagequeue/driver.AzureNamespaces.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/mongocluster/driver.MongoClusters.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/monitoring/driver.ActivityLogRecorder.ListActivityLogEvents(ActivityLogQuery) []ActivityLogEvent` | break | #2064, for #2082: OWNER-DECISIONS 23 |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/purview/driver.Purview.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/recoveryservices/driver.RecoveryServices.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/redisenterprise/driver.RedisEnterprise.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/resourcegroups/driver.ResourceGroups.RecordMove(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/signalr/driver.SignalRService.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/sqlvirtualmachine/driver.SQLVirtualMachines.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/storage/driver.AzureStorageAccounts.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/streamanalytics/driver.StreamAnalytics.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/synapse/driver.Workspaces.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/tagsatscope/driver.TagsAtScope.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/driver_api_breaks.txt` | `services/webpubsub/driver.WebPubSubService.PurgeResourceGroup(context.Context, string, string) error` | break | #2064, for #2082: OD-8, PurgeResourceGroup is Purge |
| `internal/archguard/testdata/gate_stages.txt` | `azure:scope` | stage | #2064, for #2082: scope stage |
| `internal/archguard/testdata/gate_stages.txt` | `gcp:scope` | stage | #2064, for #2082: scope stage |
| `internal/archguard/testdata/gate_stages.txt` | `kubernetes:scope` | stage | #2064, for #2082: scope stage |
| `internal/archguard/testdata/gate_stages.txt` | `oci:scope` | stage | #2064, for #2082: scope stage |
| `internal/archguard/testdata/server_state.txt` | `internal/idempotency.Keys.held` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/idempotency.keyLock.mu` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/lifecycle.Group.cur` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/lifecycle.Pool.running` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/lifecycle.generation.wg` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/memstore.Chunk.hash` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/memstore.Counter.n` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/memstore.Store.idx` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/monitoring/metricstore.Store.gen` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/monitoring/metricstore.Store.mu` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/monitoring/metricstore.Store.series` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/monitoring/metricstore.Store.watchers` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/snapshot.Gate.paused` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/snapshot.Gate.scopes` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/snapshot.pause.changed` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/snapshot.pause.over` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `internal/snapshot.pause.retired` | building-block | #2064, for #2082: building-block |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.App.installMu` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.App.installWarnings` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.App.providerSet` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.App.stuck` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.engineSet.closed` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.engineSet.drained` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.engineSet.inflight` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.engineSet.mu` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.flusher.skippedSince` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.flusher.skips` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit.scheduler.cancel` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit/install.go:startStep:lifecycle.NewGroup` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit/serverkit.go:New:chaos.New` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit/serverkit.go:New:inject.NewInjector` | process | #2064, for #2082: process |
| `internal/archguard/testdata/server_state.txt` | `server/serverkit/serverkit.go:New:snapshot.NewGate` | process | #2064, for #2082: process |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/aws/apigateway.Mock.authCache` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/aws/lambda.Mock.locationKey` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/aws/s3.versionState.removed` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/aws/sfn.execData.gen` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/aws/sqs.Mock.active` | derived | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/containerinstances.groupData.handle` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/eventgrid.Mock.resourceEvents` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/monitor.Mock.webhooks` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/resourcegroups.Mock.deleting` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/resourcegroups.Mock.failures` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/resourcegroups.Mock.members` | callback | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/azure/resourcegroups.Mock.moving` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/gcp/eventarc.Mock.deliveries` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/gcp/firestore.Mock.transactions` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/gcp/monitoring.Mock.webhooks` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/gcp/pubsub.Mock.deliveries` | transient | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/snapshot_coverage.txt` | `providers/gcp/resourcemanager.Mock.members` | callback | #2064, for #2082: not saved on purpose |
| `internal/archguard/testdata/data_plane_hosts.txt` | `*` | allow | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/error_as.txt` | `*` | debt | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/error_writer.txt` | `*` | debt | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/json_tags.txt` | `*` | debt | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/keyed_pages.txt` | `*` | allow | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/server_wiring.txt` | `*` | allow | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/server_wiring.txt` | `*` | debt | #2064, for #2082: new check, the list may only shrink |
| `internal/archguard/testdata/test_skips.txt` | `*` | allow | #2064, for #2082: new check, the list may only shrink |

## Planned guards

Guards that later commits add. This list is not parsed. Each guard moves to the table above in the commit that adds it.

- W0-Z1: `TestGuardOneFakeCredential`. W0-Z2: `TestGuardIssueTableClosed`, `TestGuardRowsRunInEveryMode`.
- Operation guards, all in `internal/archguard/operation_test.go`: `TestGuardOperationSlotSites`, `TestGuardOperationMarkersNotPathP` and `TestGuardOperationMarkersHaveRecorder` (ratchet `testdata/operation_recorder.txt`) from WS4-37; the async header and poll path guards of WS2-15.
- WS1: `TestGuardSnapshotImports`, `TestGuardNoDetachedScope`, `TestGuardRestoreHasNoSideEffects`, `TestGuardNoEngineTypeAssertion`, `TestGuardNoIPAllocInHandlers`, `TestGuardFormatBump`, `TestGuardNoReadersOfOlderLayouts`, `TestGuardGlobalTagsMatchGlobalServices`, `TestGuardRestoreAllOrNothing`, `TestGuardEncodeIsDeterministic`, `TestGuardNoWholeSnapshotBuffering`, `TestGuardBrokenStateNeverLoadsOrChanges`, `TestGuardReferenceNeverOverwritten`, `TestGuardVersionedHoldsOnlyTrackedState`, `TestGuardVersionedGenerationTracksEveryChange`.
- WS2: `TestGuardDataPlaneHostResolution`, `TestGuardDatabricksRoutesUseWorkspace`.
- WS3: `TestGuardNoImportOfServer`, `TestGuardCodecCoversEveryCode`, `TestGuardErrorStatusThroughCodec`, `TestGuardServerErrorsAsLocal`, `TestGuardDriversFromSetsClock`, `TestGuardRoutesDeclared`, `TestGuardStagesPerCloud`, `TestGuardGatesHoldNoServiceKnowledge`, `TestGuardAzureMembersRegistered`, `TestGuardContainersPerCloud`.
- The PR 1 ratchets these replace or extend: `TestGuardStagesPerCloud` replaces `TestGuardEveryListenerRunsEveryStage` and `TestGuardHandlersRunNoGateStage`, `TestGuardRoutesDeclared` extends the `TestGuardNoCatchAll<Cloud>` probes, `TestGuardFeaturesOnlyThroughChain` replaces `TestGuardInterceptorsOncePerDriver`, and `TestGuardServerWiringPassesAPI` takes `TestGuardServerImportsNoProvider` to zero lines.
- WS4: `TestGuardEveryDriverCallIsIntercepted`, `TestGuardWiringUsesRawMocks`, `TestGuardServerWiringPassesAPI`, `TestGuardFeaturesOnlyThroughChain`, `TestGuardNoPortableWrappers`, `TestGuardOneLatencyStep`, `TestGuardInjectReachesEveryListener`, `TestGuardNoBackgroundContextInProviders`, `TestGuardNoJSONInTags`, `TestGuardTopologyHasNoCloudRules`, `TestGuardStoredTypesHoldNoLock`, `TestGuardContainerFieldsUnderLock`, `TestGuardMetricsThroughStore`, `TestGuardKeyedPages`.

Planned baseline: WS3-00e, the per-package error goldens (`TestErrorsGolden` in `server/<cloud>/<svc>/errors_test.go`), lands first in PR 2, before any commit that changes an error writer or a codec (owner decision 19).

## Rules this PR enforces

One line per rule, with the guards that enforce it.

- State lives only in providers. Handlers, gates, the server layer (`cmd/cloudemu` included) and features hold no durable state, and state that still sits there gains no field: `TestGuardServerState`, `TestGuardServerStoredFields`, `TestGuardWireStateRegistries`, `TestGuardOperationStores`, `TestGuardSnapshotCoverage`, `TestGuardSnapshotCompleteness`.
- The Kubernetes data plane is `providers/kubernetes`, a provider like the others, with no exception for its state and no alias package at the old path: `TestGuardStructure`, `TestGuardServerState`.
- A shared concern is built once and every cloud plugs into it. A per-cloud copy is a violation: `TestGuardOneErrorMapperPerCodec`, `TestGuardOneServeLauncher`, `TestGuardWiringParityAWS` and its Azure, GCP and OCI siblings.
- Every listener runs every gate stage (authenticate, scope, authorize, parent, lock, audit), and no handler runs its own copy of one: `TestGuardEveryListenerRunsEveryStage`, `TestGuardHandlersRunNoGateStage`, `TestGuardEveryListenerEnforcesAuth`.
- Handlers only translate: they reach state through a `services/*/driver` interface or a portable wrapper, never a provider package, and validation, defaults and not-found or conflict checks are the provider's: `TestGuardServerImportsNoProvider`, `TestGuardHandlersCallNoOtherService`, `TestGuardHandlersWriteNoRules`.
- Interceptors run once per driver, never a copy in a handler, gate, provider or serve path: `TestGuardInterceptorsOncePerDriver`.
- An AWS query request goes to the service it is signed for (or whose endpoint host, queue URL or `Version` it names), never to whichever handler claims its `Action`: `TestGuardAWSQueryRoutesByService`.
- Providers, services, features and internal packages take time from `config.Clock`: `TestGuardClock`.
- Goroutines start only through the lifecycle package, with a context and a `Close`, and a provider's `Close` stops them: `TestGuardGoroutines`, `TestGuardProvidersCloseWorkers`.
- Providers speak no HTTP: no `net/http`, no HTTP status or wire error name in errors, outbound calls only through `internal/outbound`: `TestGuardProvidersSpeakNoHTTP`, `TestGuardProviderErrorsCarryNoHTTPStatus`, `TestGuardOutboundOnlyThroughOutbound`.
- Clean break: no aliases for old snapshot keys, no deprecated adapters, no shims. Driver interfaces only grow unless an owner decision allows a break: `TestGuardDriverMethodsOnlyGrow`, `TestGuardSnapshotKeys`.
- Folders and files follow [STRUCTURE.md](STRUCTURE.md), including the fixed list of top-level folders, no `misc`, `common`, `e2e_` or `audit_` files and the same file name in every layer: `TestGuardStructure`.
- A request a handler does not serve gets that cloud's not-implemented answer; it never falls through to another operation, and no handler claims a request for a service, namespace or API that does not exist. S3 runs bucket CRUD only for the query keys CreateBucket, DeleteBucket and ListObjects take, and any other bucket sub-resource answers 501 `NotImplemented`: `TestGuardBucketSubresourcesNeverHitBucketCRUD`, `TestGuardNoCatchAllAWS` and its Azure, GCP and OCI siblings.
- Every ratchet only shrinks, by line and by sites per line, and the required "Test" check fails when one grows: `TestGuardRatchetsOnlyShrink`, `TestGuardGatesFailClosed`.

## Breaking changes

Behaviour this PR changes on purpose, for the release notes. The commit that makes a change adds its line.

- Persistence: with `--persist`, serve no longer starts when the state file cannot be read (corrupt, truncated or another schema). It exits with an error naming the file and leaves the file alone; it used to start empty and overwrite the file at the next save. A missing or empty file still starts empty, and `cloudemu start` prints the error. Every failed save logs `error: save state file <path>: <err>`, and `/_cloudemu/health` answers 503 with `"status":"unhealthy"`, the state file and the error until a save succeeds. A failed final save on stop makes serve exit non-zero (WS1-P01, B1).
- Docker: the image has a `/data` directory owned by its user (65532), so a named volume mounted at `/data` is writable and `--persist` can save there; before, the save failed with only a warning and the state was lost on `docker rm`. The image declares no `VOLUME`, so a run without `-v` makes no anonymous volume (W0-05, B7).
- Snapshots: new sections keep state that restore, reset, rewind and restart used to drop: `aws/savingsplans`, `aws@<region>/resourceexplorer`, `gcp/filestore`, `gcp/cloudbilling`, `gcp/servicenetworking` and `gcp/cloudasset`, and Azure Event Hubs, Synapse and the Databricks data plane in `azure/handlerstate`. The EC2 section also holds Reserved Instances, and the Lambda section the layer bytes. Bytes (Lambda layers, DBFS files, workspace notebooks) are saved only with assets, so `--persist-metadata-only` brings them back empty. Write-only values (the Synapse SQL admin password, Databricks git credential tokens) are not saved (CRIT-A2).
- Wire: Savings Plans are account-wide, as on AWS. A plan bought in one region shows in every region; each region used to have its own (CRIT-A2).
- Wire: Databricks lists repos sorted by path; the order used to change from call to call (CRIT-A2).
- Wire: an S3 bucket request with a sub-resource serve does not implement (for example `?metrics`, `?analytics`, `?inventory`, `?intelligent-tiering`, `?metadataTable`, `?abac`) answers 501 `NotImplemented` instead of running DeleteBucket, CreateBucket or ListObjects, and a POST with one answers 501 instead of 405 `MethodNotAllowed` (WS4-27). This covers every query key those operations do not take, also keys S3 does not define: a list call with a cache-buster such as `?_=1700000000` used to list the bucket and now answers 501. The S3 API reference does not say what S3 does with a bucket query key it does not define, so this follows the plan; the other choice, 501 only for the sub-resource names S3 defines and other keys ignored, is the owner's to make.
- Wire: an AWS query request (`Action=` in the form) goes to the service its SigV4 credential scope names, then the endpoint host, the SQS queue URL path and `Version`, not to the first handler that knows the action. An action two services share reaches the signed one: Auto Scaling `DeletePolicy` deletes the scaling policy, where it used to run IAM `DeletePolicy`. Auto Scaling `DescribeTags` and `DeleteTags` answer `InvalidAction`, where they used to read and delete EC2 tags. SQS serves the query protocol. A query API that no handler serves answers 501 `NotImplemented`, and an unknown action gets the signed service's own error instead of another service's. Under `--enforce-auth` a query request is authorized as the action of that service: a query-form SQS `SendMessage` needs `sqs:SendMessage`, where it used to be refused as `ec2:SendMessage` (CRIT-E2).
- Wire: SQS `DeleteMessage` and `DeleteMessageBatch` take only receipt handles in the shape SQS issued. Any other string gets `ReceiptHandleIsInvalid`; in a batch the entry fails with that code and `SenderFault`. A stale handle SQS issued still succeeds. `DeleteMessageBatch` on a missing queue fails the whole call with the queue-not-found error instead of failing each entry (CRIT-E2).
- Wire: OCI Object Storage answers 404 `BucketNotFound` for a bucket that does not exist or that the caller may not read, and 404 `ObjectNotFound` for a missing object, instead of `NotAuthorizedOrNotFound` (CRIT-D2).
- Wire: the Kubernetes data plane is served at `/k8s` on the OCI port, like on the AWS, Azure and GCP ports; it used to answer 501 there (CRIT-D2).
- Auth, only with `--enforce-auth`: the OCI listener needs a request signature made with an API key a user uploaded (`UploadApiKey`), or the admin token. A POST, PUT or PATCH signature must also cover the body headers, except Object Storage `PutObject` and `UploadPart`. PAR URLs and the objects of a public bucket stay open. The Kubernetes data plane needs the cluster's kubeconfig token or the admin token; EKS clusters also take `aws eks get-token` and GKE clusters an emulator GCP token. This holds on the Kubernetes listener and on the `/k8s` routes of the cloud ports. An anonymous request gets 401 on EKS and 403 elsewhere, with the message a Kubernetes API server gives (verb, resource, group and namespace), and the health endpoints stay open. With auth off nothing changes, except that a kubeconfig carries its cluster's token instead of `cloudemu-anonymous` (CRIT-D2).
- Workers: reset, restore and shutdown stop the background work of the state they replace: EventBridge API destination deliveries, Lambda drains, Live Tail sessions and Azure resource-event deliveries. Each provider's `Close` does this, and the OCI provider now has one. EventBridge runs API destination deliveries on 64 workers with a queue of 10,000; when the queue is full the event counts as a failed invocation and goes to the dead-letter queue, as on EventBridge (CRIT-I1).
- CLI: the new serve flag `--azure-cert-file <path>` writes the certificate of the Azure HTTPS endpoint as PEM. `cloudemu start` sets it to `azure-cert.pem` in the run directory (`~/.cloudemu/azure-cert.pem` by default), so `cloudemu snapshot save` and `load` also work on a daemon that runs only Azure or only OCI (W0-09).
- Go library: the Kubernetes data plane moved from `services/kubernetes` to `providers/kubernetes`, with the same package name. `kubernetes.StubToken` is gone, and `RenderKubeconfig` takes the cluster token as a fourth argument (CRIT-D2).
- Go library: a server built from hand-made `Drivers` serves these services only when it gets their store. In `awsserver.Drivers`: `ReservedInstances`, `SavingsPlans` (now a `*savingsplans.Mock`, it was a bool) and `ResourceExplorer`. In `gcpserver.Drivers`: `Filestore`, `CloudBilling`, `ServiceNetworking` and `CloudAsset`. `NewFromProvider` sets them (CRIT-A2).
- Go library: the OCI server's `New` panics when `EnforceAuth` is on and `Drivers.Identity` does not implement the IAM driver capability `OCIAPIKeys` (CRIT-D2).
- Internal: `memstore` `Update`, `UpdateOrDelete` and `Mutate` give the callback a clone when the stored type is a `Cloner` (the types in `internal/clonegen/types.txt`), so a write through a value from `Get` is lost at the next update; `TestGuardCloneStoresNoWriteThroughGet` fails such a write (WS4-20).

## Testing like a real user

Real-user tests drive CloudEmu the way a user does: real SDKs, real CLIs and real Terraform against `cloudemu serve` and the Docker image, plus persistence round trips. They live in `cmd/cloudemu/<feature>_test.go` and `contrib/terraform`, on the harness in `internal/servetest`. SDK clients come from `internal/sdkconfig`. See [STRUCTURE.md: Where tests live](STRUCTURE.md#8-where-tests-live).

### Environment

| Env | Meaning |
|---|---|
| `CLOUDEMU_BIN` | binary for serve (binary mode) and for host-side `cloudemu` verbs in both modes |
| unset `CLOUDEMU_BIN` | build `./cmd/cloudemu` once per test process with the caller's `GOCACHE`, `GOMODCACHE`, `GOFLAGS` and `GOEXPERIMENT`; only the serve process gets the minimal environment |
| `CLOUDEMU_IMAGE` | Docker mode |
| `CLOUDEMU_ENGINES_IMAGE` | the `contrib/server` (`:engines`) image for the documented `docker run` rows and `TestServeEnginesImage`; unset in Docker mode: those rows skip with `servetest-skip(tool-missing)` |
| `CLOUDEMU_SERVE_RACE=1` | build serve with `-race` |
| `CLOUDEMU_PORT_BASE`, `CLOUDEMU_PORT_COUNT` | fixed port range with a lock file in `os.TempDir()`; unset: free ports, 3 retries |
| `CLOUDEMU_REQUIRE_TOOLS=docker,aws,kubectl,az,gcloud,tofu` | a listed tool that is missing fails instead of skipping |
| `CLOUDEMU_LEG=aws\|azure\|gcp\|other` | run only this CI leg's instances; unset runs all |
| `CLOUDEMU_SERVE=guards` | Test job only: start only instances marked `InTestJob()` (guards and harness self-tests); every other serve test skips with `servetest-skip(real-user-job)` |
| `CLOUDEMU_HEAVY=1` | run tests that call `servetest.Heavy(t)` |
| `CLOUDEMU_SCALE=1` | large sizes of the scale rows (nightly and manual dispatch) |
| `CLOUDEMU_TF_LEG=aws\|azure\|gcp\|k8s\|oci`, or `<leg>-inprocess\|<leg>-serve` | Terraform rows of one cloud, or of one backend of its rows (`aws-serve`); unset runs all |
| `CLOUDEMU_DOCKER_MODES=all` | image mode runs every round-trip mode (nightly and manual dispatch); unset: AdminRestore, Crash, Volume |

The serve process gets only `PATH` and a temporary `HOME`, so no real cloud setting reaches it. CLI tests build their environment from scratch (`servetest.CLIEnv`): fake credentials, private config folders, a dead proxy, and `CLOUDSDK_CONFIG` on every `gcloud` call. Tests talk to 127.0.0.1 only.

Each instance gets its own run dir `<temp>/.cloudemu` holding the endpoints file, the admin token and the Azure listener's certificate, as `cloudemu start` lays out `~/.cloudemu`. Host verbs run with `HOME=<temp>` (`Instance.CLI`), so `cloudemu snapshot save s` finds the instance the way it finds a user's daemon in `~/.cloudemu`. The Azure listener serves a harness certificate (SANs `127.0.0.1`, `localhost`, `host.docker.internal`, `*.<shard>.azuredatabricks.net`, `*.<region>.kusto.windows.net`, `*.vault.azure.net`) unless the test asks for serve's default one with `WithDefaultTLS`. The harness runs on Linux and macOS, like the verbs it drives.

### Docker mode

With `CLOUDEMU_IMAGE` set, `servetest.Start` runs the image instead of the binary, the way a user runs it: `docker run` with every listener published on `127.0.0.1` with the same port inside and outside, serve bound to `0.0.0.0` with `--advertise-host 127.0.0.1`, and the instance's temp dir (run dir, certificates, state file) bind-mounted at `/run/cloudemu`, so the endpoints file and the state file are on the host. Bind-mount instances run as the host user, because the image user writes state files `0600` that a Linux runner user could not read back. `WithVolume` keeps the image user and puts the state file in a named volume at `/data`, the documented Docker setup; in binary mode such a test skips with `servetest-skip(other-mode)`. A restart is `docker stop` (graceful) or `docker kill -s KILL` (crash), `docker rm -v`, and a new `docker run` with the same ports, flags and volume. Every container and volume carries the label `cloudemu.servetest=<run id>`, and cleanup removes only those of the test. Host-side `cloudemu` verbs use `CLOUDEMU_BIN` in both modes.

The `docker run` commands the docs show run as written. `cmd/cloudemu/testdata/docker_commands.txt` lists them (`TestGuardDocumentedDockerCommands` keeps it complete), and `TestDockerDocumentedCommands` starts each with `servetest.StartDockerCommand` on the plain image and, with `CLOUDEMU_ENGINES_IMAGE`, the engines image: the documented options and command, every listener port published on `127.0.0.1` and named volumes replaced by labeled volumes of the test. Each listener the command selects must answer from the host: AWS, GCP and OCI over HTTP, Azure and Kubernetes over HTTPS verified against the chain the listener presents.

The engines image parses its own flags and has its own entrypoint, so listeners that answer do not prove it keeps a user's data. `TestServeEnginesImage` runs, in every leg, that leg's persistence and `--enforce-auth` rows on it: every state round-trip row in the Docker modes (`servetest.RunOn`), the volume restart P07, the `--persist` restart and restore rows, and every `TestServeEnforceAuth` row. `servetest.WithImage(servetest.ImageEngines)` starts any instance on it; in binary mode it skips with `servetest-skip(other-mode)`.

None of those rows selects an engine. Real Postgres through the served engines image is proven by `contrib/server/smoke-engines.sh` in the Contrib (server) job: it builds the image, starts it with `CLOUDEMU_DB=postgres`, creates an RDS instance with the AWS CLI and runs `SELECT 1` with `psql`. It runs only on a PR that changes `contrib/server`, `contrib/realengine`, `contrib/dockerengine`, `server/serverkit` or `server/serveflags`. In the other Real-user leg, `TestDockerDocumentedCommands` starts the engines image with `-e CLOUDEMU_DB=postgres` and checks that the MODE banner shows Postgres real, but it does not query it. The Real-user engine step (`TestRDSEmbeddedPostgresRoundTrip`) starts the `contrib/server` app in process on embedded Postgres, as Contrib (server) does, so it proves the engine wiring and not a served process.

### Legs

CI runs the real-user tests in four legs: `aws`, `azure`, `gcp` and `other`. A row's leg is the first segment of its name (`oci`, `k8s` and `openshift` map to `other`). A test whose name starts with something else declares its leg with `servetest.WithLeg(...)`; `Start` without a leg fails the test. A test that drives several clouds, the Kubernetes data plane, OCI, OpenShift, or no cloud API at all takes `other`, and so does every `servetest.Heavy` test. The `cloudemu` verb rows run in the `aws` leg. A leg that is not one of the four, in `WithLeg` or in `CLOUDEMU_LEG`, fails the test, since its rows would skip as another leg's everywhere. A skipped test prints one of the fixed markers `servetest-skip(other-leg|other-mode|real-user-job|heavy|tool-missing|short)`, so CI can tell an allowed skip from a hidden one; the tests in `cmd/cloudemu` skip only through `servetest` (`SkipInShort`, `ToolUnusable`, `RequireTool`, `Heavy`, `SkipOtherLeg`), never with a bare `t.Skip` (`TestGuardRealUserLegs`).

### Round-trip modes

Every state row runs through each persistence mode. `TestServeStateRoundTrip/<mode>/<cloud>/<service>/<resource>` is one cell. A cell creates the row, reads it, makes the round trip and reads it again: the second read must equal the first, and the first must return every value of the row's `Want` (the names, tags, settings and content its `Create` wrote), so a field that is wrong on every read fails the row too. A row without `Want` fails the run.

| Mode | Subtest | What it does |
|---|---|---|
| AdminRestore | `admin-restore` | GET the snapshot, reset, POST it back |
| Rewind | `rewind` | save a named snapshot, reset, rewind |
| CrossProcessRestore | `cross-process-restore` | `cloudemu snapshot save s` on A, stop A, start a fresh B on the same home, `cloudemu snapshot load s` |
| Graceful | `graceful` | `--persist on-shutdown`, graceful stop, start again |
| Crash | `crash` | `--persist on-request`, a sentinel write, wait for the state file, kill, start again |
| Volume | `volume` | Docker only: named volume, `docker rm -v`, `docker run` |

Binary mode runs every row in the five non-Docker modes. Docker mode runs AdminRestore, Crash and Volume on every PR, and every mode nightly and on manual dispatch.

### Row names

A row is named `<cloud>/<service>/<resource>`, for example `aws/s3/bucket`. Rows that belong to no single cloud start with `serve/`, `cli/` or `library/`. Names are unique across every table. Run one row in every mode with an empty first element: `go test -run 'TestServeStateRoundTrip//aws/s3/bucket' ./cmd/cloudemu`.

### Terraform

`contrib/terraform/lifecycle_test.go` runs every fixture under `contrib/terraform/fixtures/` through its whole lifecycle with real OpenTofu (Terraform works too). A cell is `TestTerraformLifecycle/<row>/<backend>/<step>`. The row is the fixture directory name (`basic`, `azure-core`), or `<fixture>-<flag>` for a serve-flag row over an existing fixture (`basic-enforce-auth`); there is no cloud prefix, because the leg is a column of the table. The `inprocess` backend is the AWS wire handler in an `httptest` server; `serve` is `cloudemu serve` through `servetest` (the image when `CLOUDEMU_IMAGE` is set), started with `--persist-strategy on-shutdown`.

| Step | What it checks |
|---|---|
| `init` | `tofu init` with the committed `.terraform.lock.hcl`; the only step that may use the internet (provider download) |
| `apply` | apply with `tag_value=v1` |
| `plan` | no changes |
| `update` | the plan with `tag_value=v2` shows a change, and apply makes it in place |
| `plan-after-update` | no changes |
| `import` | `state rm` and `import` of every managed resource, then no changes, except arguments the provider never reads back (`importIgnore()`), which are applied first |
| `snapshot-restore` | serve only: `/_cloudemu` snapshot, reset, restore, then no changes |
| `persist-restart` | serve only: graceful restart with `--persist`, then no changes |
| `destroy` | destroy |
| `import-missing` | importing each destroyed resource into an empty workdir fails with "Cannot import non-existent remote object", or with the provider's own not-found message where its importer looks the object up first (`importMissingErrors()`) |

Steps run in this order and stop at the first failure. Every fixture declares a `tag_value` variable and uses it on at least one resource. Every command after `init` runs with a dead proxy (`127.0.0.1:9`, `NO_PROXY=127.0.0.1,localhost`) and without any cloud credential from the parent environment, so a provider cannot reach a real cloud. A row may limit `Steps` or mark a step with a gap (`Gaps map[step]*servetest.Gap`). `CLOUDEMU_TF_LEG` selects one leg's rows, or one backend of them (`aws-serve`); CI runs one `Terraform (<leg>)` job per leg on every PR behind the "Contrib (terraform)" gate: `aws-inprocess` and `aws-serve` (the aws rows split by backend, so each job finishes well inside its timeout), `azure`, `gcp`, `k8s` and `oci`. A skip other than another leg's test fails the job, and each Real-user leg runs one fixture on the image. `TestGuardEveryFixtureRuns` keeps every fixture in a leg.

Per leg, the test passes what a user's pipeline would pass:

- `azure`: the listener as `metadata_host`, its CA in `SSL_CERT_FILE`, and an HTTPS proxy that tunnels every `CONNECT` to the Azure listener, because azurerm dials a new Key Vault's `https://<vault>.vault.azure.net/` itself. Go on macOS ignores `SSL_CERT_FILE`, so the leg skips there; CI runs it on Linux.
- `gcp`: the listener as `endpoint`; each fixture sets a `*_custom_endpoint` for every API it uses.
- `k8s`: the test creates an EKS cluster over the EKS REST API and passes its endpoint, CA and a token to the kubernetes provider.
- `oci`: a generated API signing key, and `CLIENT_HOST_OVERRIDES` pointing the provider's SDK clients at the OCI listener.

### Known gaps and the closer rule

A row that fails today because of an open issue carries a gap:

```go
Gap: &servetest.Gap{Issues: []string{"B1"}, Symptom: `<regexp the failure matches today>`}
```

- `Symptom` is a regular expression. A failure that matches it logs `known gap <ids>` and passes; any other failure fails the test.
- A row whose gap starts passing fails with `<ids> fixed here: remove the Gap`, so the fix commit must remove the gap. `Flaky` gaps (races) may pass.
- A gap may name only open issues from the table above. The issue test (a `.t` commit) adds the gap and lands right before the fix commit that removes it.
- A gap or ratchet line may name an issue only if that issue's closer comes at or after the commit that removes the gap or line. `TestGuardKnownIssueIDs` fails at the closer if this was broken.
- A commit that moves a ratchet site updates the line's path in the same commit. A commit between a `.t` and its fix that changes how a gap row fails updates the row's `Symptom`.
- A row that fails only in some modes or Terraform steps keeps the passing part in the baseline (`Case.Modes`, fixture `Steps`); the issue test adds the failing part with its gap.

### Databricks and Kusto hosts

The Databricks data plane is served at the workspace host (`adb-<id>.<n>.azuredatabricks.net`) and Kusto at the cluster host (`<cluster>.<region>.kusto.windows.net`). Tests use `sdkconfig.Databricks` and `sdkconfig.Kusto`, whose transport dials the Azure listener but keeps that host as the `Host` header and TLS server name. To do the same as a user, add a hosts file entry that points the workspace or cluster host at 127.0.0.1, and use the Azure port.

### Per-commit check

CI runs only on pushed heads, so every commit of a branch is checked on its own in a clean worktree:

```bash
cd -P "$WT"   # clean worktree of the branch
for c in $(git rev-list --reverse "$STAGE_START"..HEAD); do
  git checkout -q "$c"
  pkgs=$(git diff-tree --no-commit-id --name-only -r "$c" | grep '\.go$' | xargs -n1 dirname | sort -u | sed 's|^|./|')
  GOMAXPROCS=2 go build ./... && go vet $pkgs \
    && go test -count=1 -run "$(verify_run "$c")" $(verify_pkgs "$c") \
    && go test -count=1 -run TestGuard ./internal/archguard ./persist \
    || echo "FAIL $c"
done
```

`verify_run` and `verify_pkgs` read the commit's `RUN=` and `PKGS=` from its plan item. `cmd/cloudemu` and `contrib/terraform` always get `-run`.

## CI must protect every fix

- Every new PR adds or keeps the real-user tests and guards for what it changes, so no later PR can break a fix without CI going red.
- Real-user tests cover every way to run CloudEmu: the Docker image, the `cloudemu serve` binary and its commands, the in-process SDK-compat server, the typed Go library with its interceptor features, real SDKs, real CLIs, real Terraform, and persistence round trips.
- Guards run in the normal Test job, where only guard and harness instances start serve (`CLOUDEMU_SERVE=guards`). The real-user tests run in the "Real-user (Docker)" job: one leg per cloud, each on the binary from the Build job and then on the Docker image the image job builds once per run. Contrib (testcontainers) runs its container tests on the same image.
- Every `docker run` command the docs show runs on every PR that changes code, a Dockerfile, a document with a `docker run` line or a workflow: the other leg starts each line of `cmd/cloudemu/testdata/docker_commands.txt` on the plain image and on the engines image (`contrib/server/Dockerfile`, built in the same image job), and every listener the command selects must answer from the host. `TestGuardDocumentedDockerCommands` fails when the docs show a command the table lacks.
- The "Real-user (Docker)" job and "Contrib (terraform)" fail the PR, and so do Format (`gofmt -l .`), Lint (`golangci-lint --new-from-rev` against the base branch, in the root module and in every contrib module), Tidy (every module), Generate (`go generate ./...` changes nothing) and the contrib module tests, including the real engines of `contrib/realengine` and `contrib/dockerengine`. No check is report-only or `continue-on-error`; `TestGuardRealUserLegs` and `TestGuardEveryModuleChecked` keep it that way, and `TestGuardGatesFailClosed` runs the gates. The "Test" gate also needs Build, Race, Tidy, Generate, Compat matrix, Structure, Ratchets and the four contrib module jobs (server, realengine, dockerengine, testcontainers), so each of them fails the required "Test" check.
- After every real-user `go test -json` step, `internal/servetest/runcheck` fails the step on a failed test, on a skip other than a test of another leg or mode, and on fewer passed rows than `internal/servetest/runcheck/rows.txt` lists, so a step cannot pass with its rows filtered or skipped away. The Terraform steps count only the steps of `TestTerraformLifecycle`, so the module's guard and unit tests cannot hide a fixture that lost its lifecycle steps. The minimums only rise (`TestGuardRowFloorsOnlyRise`), every row that needs serve runs in such a step (`TestGuardRealUserRowsRunInCI`), and every run keeps its JSON output as an artifact.
- Nightly and on manual dispatch (`workflow_dispatch`), "Real-user nightly" runs each leg again with the large scale sizes (`CLOUDEMU_SCALE=1`), every round-trip mode on the image (`CLOUDEMU_DOCKER_MODES=all`) and the load rows on a serve built with `-race`, and Race runs the whole tree under `-race`. Before an architecture PR merges, one green dispatch run on its head is linked in the PR description.
- The ruleset "development checks" on `development` requires Test, Real-user (Docker), Contrib (terraform), Lint and Format (owner decision 22). These job names are a contract: renaming one breaks the ruleset. It must be Active after this PR merges. No agent changes GitHub settings.
