# Chaos Engineering

CloudEmu can make services fail or slow down for a set period of time. This lets your tests exercise the code that handles cloud failures.

## How it works

The chaos engine is an interceptor. Pass it to a provider with `config.WithInterceptors`, then apply scenarios at runtime. Each scenario affects every driver call it matches, whether the call comes from the Go API or from an SDK behind the wire server.

Chaos is set up in-process (library mode), because you pass the engine in Go. That is different from integrating cloudemu with a running app, which uses [server mode and an SDK endpoint override](integration.md) and does not expose chaos. The `httptest.NewServer` below is the in-process wiring. It is not a suggestion to start cloudemu from a `_test.go` file for integration tests.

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

Every driver call that can return an error is covered. Calls one service makes on another inside the provider are not: an outage of `kms` fails KMS calls, not an S3 write that encrypts with a KMS key.

## Inspecting what happened

```go
events := engine.Recorded()  // every Effect that was applied, with the call's labels
engine.Reset()               // clear the buffer between test phases
```

## Planned

- `SlowDegradation` (latency ramps up over a window)
- `BurstFailure` (N consecutive failures)
- `NetworkPartition` (cross-service: A → B fails, B → A is fine)
- Pre-built scenarios based on real cloud incidents (e.g. the 2017 AWS us-east-1 S3 outage)
- Cascade failures via the dependency graph
