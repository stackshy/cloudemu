# Chaos

What does your app do when S3 is down, or when a call suddenly takes five seconds? With CloudEmu you can find out. You tell it which calls should fail or slow down, and for how long.

```sh
cloudemu start
cloudemu chaos apply --scenario outage --native s3 --duration 30s
```

For the next 30 seconds every S3 call gets "service unavailable". Then S3 works again by itself.

There are two tools. `chaos` is for bad weather: it lasts for a while and then ends. `inject` is for precise faults: this call, this error, until you take it away.

## On a running server

### Bad weather

```sh
cloudemu chaos apply --scenario latency --cloud gcp --service storage --latency 200ms --duration 30s
cloudemu chaos list
cloudemu chaos stop c-1     # one of them, or all of them without an id
```

| Scenario | Also needs | Effect |
|---|---|---|
| `outage` | | every call returns `Unavailable` |
| `latency` | `--latency 200ms` | every call takes that much longer |
| `failure` | `--rate 0.2` | that share of the calls returns `Unavailable` |
| `throttle` | `--rps 10` | calls above that number per second return `Throttled` |

### Precise faults

```sh
cloudemu inject set --native s3 --operation PutObject --code Throttled
aws --endpoint-url http://localhost:4566 s3api put-object --bucket photos --key cat.jpg
# An error occurred (SlowDown) when calling the PutObject operation

cloudemu inject list
cloudemu inject clear --native s3     # or every rule without a filter
```

If the call seems to hang for a moment, that's the AWS CLI. It retries throttled calls before it gives up, as it would against the real S3.

By default the rule hits every matching call. `--policy` changes that:

| Policy | Fails |
|---|---|
| `--policy nth --n 3` | every third call |
| `--policy countdown --n 3` | the first three calls. Good for testing retries |
| `--policy probabilistic --p 0.5` | about half of them |

### Which calls?

Both tools take the same filters. Give at least one.

- `--cloud`: `aws`, `azure`, `gcp`, `oci`, `openshift` or `kubernetes`
- `--service`: the kind of service, with the same name in every cloud, such as `storage`, `compute`, `database` or `messagequeue`
- `--native`: the name in one cloud, such as `s3`, `blobstorage` or `gcs`

`inject` also takes `--operation`. This is the name of the Go method behind the API call, and that isn't always the name in the API. For example, S3 `CreateBucket` is `CreateBucketWithOptions`, and DynamoDB `PutItem` is `PutItemConditional`. If a rule doesn't hit, leave the operation out.

### With serve or Docker

The commands above find a server that you started with `cloudemu start`. For any other one, use HTTP. It works on the port of every cloud:

```sh
curl -X POST http://localhost:4566/_cloudemu/chaos \
  -d '{"scenario":"latency","cloud":"gcp","service":"storage","latency":"200ms","duration":"30s"}'
curl http://localhost:4566/_cloudemu/chaos
curl -X DELETE http://localhost:4566/_cloudemu/chaos/c-1

curl -X POST http://localhost:4566/_cloudemu/inject \
  -d '{"native":"s3","operation":"PutObject","code":"Throttled","message":"slow down","policy":{"type":"nth","n":3}}'
curl http://localhost:4566/_cloudemu/inject
curl -X DELETE 'http://localhost:4566/_cloudemu/inject?native=s3&operation=PutObject'
```

The fields have the names of the flags. A `DELETE` without an id or a filter removes everything.

`code` can be `NotFound`, `AlreadyExists`, `InvalidArgument`, `FailedPrecondition`, `PermissionDenied`, `Throttled`, `Internal`, `Unimplemented`, `ResourceExhausted`, `Unavailable`, `Unauthenticated` or `Aborted`.

### Good to know

- A reset clears all rules and scenarios. Loading a snapshot doesn't touch them, and a snapshot doesn't contain them.
- When several rules match a call, the oldest one that fires wins. Setting the same rule again replaces it.
- With `--enforce-auth` the HTTP calls need the admin token.
- The error arrives in the format your SDK expects. Some services still send a plain 500 where the real cloud would send a more specific status.
- You can't break calls to the Kubernetes API itself, nor a few parts such as Azure resource groups.

## In Go

Create an engine, hand it to the provider and apply scenarios while your test runs:

```go
engine := chaos.New(config.RealClock{})
defer engine.Stop()

aws := cloudemu.NewAWS(config.WithInterceptors(engine))

outage := engine.Apply(chaos.ServiceOutage("storage", 5*time.Second))
err := aws.S3.CreateBucket(ctx, "photos")    // fails
errors.Is(err, chaos.ErrChaosInjected)       // true
outage.Stop()                                // don't wait for the end
```

An SDK that talks to a server built on this provider sees the same failures. With a `config.FakeClock` you decide when the outage is over, and delays don't really wait.

| Scenario | Effect |
|---|---|
| `ServiceOutage(svc, duration)` | every call returns `Unavailable` |
| `LatencySpike(svc, extra, duration)` | every call takes `extra` longer |
| `ProbabilisticFailure(svc, op, err, p, duration)` | a share `p` of the calls returns `err` |
| `Throttle(svc, op, qps, duration)` | more than `qps` calls per second return `Throttled` |
| `Composite(scenarios...)` | several at once. Delays add up, the first error wins |
| `Only(filter, scenario)` | the scenario, but only for some calls |

`svc` is the kind of service, such as `storage`. Leave `svc` or `op` empty to match all of them. To hit one cloud only, wrap the scenario:

```go
// GCS fails. S3 and Blob Storage keep working.
engine.Apply(chaos.Only(
    chaos.Filter{Cloud: "gcp", Native: "gcs"},
    chaos.ServiceOutage("storage", 5*time.Second),
))
```

Afterwards, `engine.Recorded()` tells you which calls were hit (the last 100,000), and `engine.Reset()` clears that list.

One thing may surprise you: calls that services make to each other are never hit. With a KMS outage your own KMS calls fail, but S3 can still encrypt an object with a KMS key.

To fail single calls from Go, use the [injector](features.md#watch-slow-down-or-break-your-calls).
