# Chaos Engineering

CloudEmu can make services fail or slow down for a set period of time. This lets your tests exercise the code that handles cloud failures.

## How it works

The chaos engine is an interceptor. Pass it to a provider with `config.WithInterceptors`, then apply scenarios at runtime. Each scenario affects every driver call it matches, whether the call comes from the Go API or from an SDK behind the wire server. The chain it runs in is described in [Architecture](architecture-details.md#interceptors).

There are two ways to use it:

- **A running server** (`cloudemu serve` or the Docker image): `cloudemu inject` and `cloudemu chaos`, or the HTTP endpoints below. This works for an app in any language.
- **Go library mode**: you pass the engine to a provider yourself.

## On a running server

### Fail chosen calls

`inject` makes the calls a rule selects fail with an error you choose:

```bash
cloudemu inject set --native s3 --operation PutObject --code Throttled
aws s3api put-object --bucket demo --key k      # fails
cloudemu inject list
cloudemu inject clear --native s3               # or clear with no filter: every rule
```

The same over HTTP, on any cloud listener:

```bash
curl -X POST http://127.0.0.1:4566/_cloudemu/inject \
  -d '{"native":"s3","operation":"PutObject","code":"Throttled","message":"slow down","policy":{"type":"nth","n":3}}'
curl http://127.0.0.1:4566/_cloudemu/inject
curl -X DELETE 'http://127.0.0.1:4566/_cloudemu/inject?native=s3&operation=PutObject'
curl -X DELETE http://127.0.0.1:4566/_cloudemu/inject
```

| Field | Meaning |
|---|---|
| `cloud` | `aws`, `azure`, `gcp`, `oci`, `openshift` or `kubernetes` |
| `service` | the capability label, the same in every cloud: `storage`, `compute`, `database`, ... |
| `native` | the provider's own name: `s3`, `blobstorage`, `gcs`, ... |
| `operation` | the driver method behind the API call (see below) |
| `code` | `NotFound`, `AlreadyExists`, `InvalidArgument`, `FailedPrecondition`, `PermissionDenied`, `Throttled`, `Internal`, `Unimplemented`, `ResourceExhausted`, `Unavailable`, `Unauthenticated` or `Aborted` |
| `message` | the error text (default `injected <code>`) |
| `policy` | `{"type":"always"}` (default), `{"type":"nth","n":3}` (every third call), `{"type":"countdown","n":3}` (the first three calls) or `{"type":"probabilistic","p":0.5}` |

A rule needs at least one of `cloud`, `service` and `native`. Setting the same rule again replaces it. When several rules match a call, the first one set whose policy fires wins.

`operation` is the Go method the server calls, not always the API's name: an S3 `CreateBucket` runs `CreateBucketWithOptions`, a DynamoDB `PutItem` runs `PutItemConditional`. Leave it out to fail every call of the service.

### Outages, latency and throttling

`chaos` starts a scenario that ends by itself:

```bash
cloudemu chaos apply --scenario latency --cloud gcp --service storage --latency 200ms --duration 30s
cloudemu chaos list
cloudemu chaos stop c-1     # or stop with no id: every scenario
```

```bash
curl -X POST http://127.0.0.1:4566/_cloudemu/chaos \
  -d '{"scenario":"latency","cloud":"gcp","service":"storage","latency":"200ms","duration":"30s"}'
# {"id":"c-1","scenario":"latency",...,"expires":"..."}
curl http://127.0.0.1:4566/_cloudemu/chaos
curl -X DELETE http://127.0.0.1:4566/_cloudemu/chaos/c-1
curl -X DELETE http://127.0.0.1:4566/_cloudemu/chaos
```

| `scenario` | Needs | What it does |
|---|---|---|
| `outage` | | every matching call returns `Unavailable` |
| `latency` | `latency` | every matching call takes that much longer |
| `failure` | `rate` (above 0, at most 1) | that fraction of the matching calls returns `Unavailable` |
| `throttle` | `rps` | calls beyond `rps` per second return `Throttled` |

`cloud`, `service` and `native` select the calls as for `inject`, and `duration` is always needed.

### Good to know

- `POST /_cloudemu/reset` clears every rule and scenario. They are never saved in a snapshot, and a restore or rewind leaves them as they are.
- With `--enforce-auth` both endpoints need the [admin token](standalone-server.md#under---enforce-auth). The commands read it from the run directory or `CLOUDEMU_ADMIN_TOKEN`.
- An answer has the error format of the protocol, but not yet always the status and code the real cloud uses for a throttled or denied call. Some services answer a plain 500 for now.
- Calls to the Kubernetes API itself are not covered yet. Azure resource groups and a few other services without a driver interface are not either.

## In Go

The `httptest.NewServer` below is the in-process wiring. It is not a suggestion to start cloudemu from a `_test.go` file for integration tests; use [server mode and an SDK endpoint override](integration.md) for those.

```go
import (
    "github.com/stackshy/cloudemu/v2"
    "github.com/stackshy/cloudemu/v2/features/chaos"
    "github.com/stackshy/cloudemu/v2/config"
    awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

engine := chaos.New(config.RealClock{})
defer engine.Stop()

// The same provider works for the Go API and the SDK-compat path.
cloud := cloudemu.NewAWS(config.WithInterceptors(engine))

srv := awsserver.New(awsserver.Drivers{S3: cloud.S3})
ts  := httptest.NewServer(srv)

// Apply a scenario; SDK calls during the window will fail or slow down.
engine.Apply(chaos.ServiceOutage("storage", 5*time.Second))
```

`chaos.New` needs a clock. With a `config.FakeClock` the windows follow `Advance`, and an injected delay returns at once.

## Scenarios

| Scenario | What it does |
|---|---|
| `ServiceOutage(svc, duration)` | Every call to `svc` returns `Unavailable` until the window expires |
| `LatencySpike(svc, extra, duration)` | Adds `extra` latency on every call to `svc` |
| `ProbabilisticFailure(svc, op, err, p, duration)` | Returns `err` on a fraction `p` of calls to `svc.op` |
| `Throttle(svc, op, qps, duration)` | Returns `Throttled` once a token bucket of `qps` calls, refilled at `qps` per second, is empty |
| `Composite(scenarios...)` | Combines several scenarios; latencies sum, first error wins |
| `Only(filter, scenario)` | Narrows a scenario to the calls the filter matches |

`engine.Apply` returns an `*Active` handle. Call `.Stop()` on it to end the scenario before it expires.

The errors of `ServiceOutage` and `Throttle` match `errors.Is(err, chaos.ErrChaosInjected)`.

## Choosing the calls

`svc` is the capability label of a service, the same in every cloud: `storage`, `compute`, `database`, `cache`, `dns`, `iam`, `messagequeue` and so on. An empty `svc` or `op` matches any. To pick one cloud or one native service, narrow the scenario:

```go
// GCS fails; S3 and Blob Storage on the same engine do not.
engine.Apply(chaos.Only(
    chaos.Filter{Cloud: "gcp", Native: "gcs"},
    chaos.ServiceOutage("storage", 5*time.Second),
))
```

Every driver call that can return an error is covered. Calls one service makes on another inside the provider are not: an outage of `kms` fails KMS calls, not an S3 write that encrypts with a KMS key. There is no option to change that yet (it is on the list of [known gaps](architecture-rules.md#deferrals)).

## Inspecting what happened

```go
events := engine.Recorded()  // the Effects that were applied, with the calls' labels (the latest 100,000 at most)
engine.Reset()               // clear the buffer between test phases
```

## Planned

- `SlowDegradation` (latency ramps up over a window)
- `BurstFailure` (N consecutive failures)
- `NetworkPartition` (cross-service: A → B fails, B → A is fine)
- Pre-built scenarios based on real cloud incidents (e.g. the 2017 AWS us-east-1 S3 outage)
- Cascade failures via the dependency graph
