# Architecture details

This page is for looking things up while you change CloudEmu. Read [architecture.md](architecture.md) first: it explains the whole picture in a few minutes.

## Adding an operation

Say SQS had no `PurgeQueue` yet. These are the places you would touch:

1. **The interface.** Add the method to `MessageQueue` in `services/messagequeue/driver/driver.go`:

   ```go
   PurgeQueue(ctx context.Context, queue string) error
   ```

   Interfaces only grow. Changing a method would break code that uses it.

2. **The provider.** Implement it in `providers/aws/sqs`, with the errors the real service returns. Return a `cerrors` code and no HTTP status:

   ```go
   func (m *Mock) PurgeQueue(_ context.Context, queue string) error {
       qd, ok := m.accessQueue(queue)
       if !ok {
           return errors.Newf(errors.NotFound, "queue %q not found", queue)
       }
       // drop the messages
   }
   ```

   Azure Service Bus and Pub/Sub implement the same interface, so they need the method as well.

3. **The generated code.** Run `go generate ./...`. It writes the interceptor code and the coverage pages. Commit what it changes, and never edit those files by hand.

4. **The handler.** Decode the request in `server/aws/sqs`, call the driver and write the response:

   ```go
   if err := h.mq.PurgeQueue(r.Context(), req.QueueURL); err != nil {
       writeErr(w, err)
       return
   }
   ```

   `writeErr` looks up the wire error for the `cerrors` code. A code that needs a special answer goes in the table in `errors.go`.

5. **The tests.** Write one for the provider and one that uses the real AWS SDK against the handler. If the operation changes a Terraform resource, extend its fixture in `contrib/terraform` as well.

Other changes start somewhere else.

- To add a service, read [STRUCTURE.md](STRUCTURE.md#6-where-new-code-goes). Then look at the factory `providers/<cloud>/<cloud>.go` and the handler list `server/<cloud>/<cloud>.go`.
- To change a check that applies to every service of a cloud, open `server/<cloud>/gates.go` and the file of that stage.
- To let one service react to another, go to the factory. The services are connected there.
- To add something that acts on every call, write an interceptor in `features/`.
- To add an OCI service, read [Adding an OCI service](contributing/oci.md).

## Request pipeline

Every HTTP request goes through the same stages in the same order. (Calls to the gRPC port of Bigtable do not yet.) The first one that fails answers the request, in the error format of the service that was called.

1. **slot** prepares a place for the operation a slow call starts.
2. **route** finds the handler.
3. **authenticate** checks the credentials, only with `--enforce-auth`.
4. **admit** refuses what the cloud refuses at the door, such as an Azure call without an api-version.
5. **scope** finds the region, subscription or project.
6. **choose** picks the handler again when it depends on the scope.
7. **authorize** checks IAM policies, on AWS and only with `--enforce-auth`.
8. **containers** checks that the place of a resource exists: the subscription, the resource group and the registered provider on Azure, the project on GCP.
9. **locks** checks Azure management locks.
10. **handler** serves the request.

Two cases are special. A route can be public, such as a token endpoint, and then needs no credentials. A request that no handler knows is refused after admit, so under `--enforce-auth` a caller has to sign in before CloudEmu tells it what is missing.

On Azure the admit stage asks `providers/azure/rpregistration` whether the resource type has the api-version. Its catalog, `api_versions.json`, comes from the specifications Azure publishes. To update it, check out [azure-rest-api-specs](https://github.com/Azure/azure-rest-api-specs) and run `go run ./internal/azurespecgen -specs <checkout>`.

Each cloud fills in the stages in `server/<cloud>/gates.go`. The code there knows nothing about a single service. When a service is different, the difference is a field of its `Route`.

CloudTrail, the Activity Log and Cloud Audit Logs are written around the handler, so they see how the call ended.

Sometimes a handler needs another resource of the same cloud. It then sends a request through `Server.Internal`, which runs all the stages except authenticate. The caller stays the one of the outer request.

[auth.md](auth.md#stages-per-cloud) shows what each cloud does in each stage.

## Interceptors

Pass interceptors when you create a provider:

```go
rec := recorder.New(config.RealClock{})
aws := cloudemu.NewAWS(config.WithInterceptors(rec))
```

They run in a fixed order, whatever order you list them in: recorder and metrics on the outside, then latency, the rate limit, chaos, and injected errors. So the recorder also sees a failure that was injected.

A few things to know:

- One request can make several driver calls. It still counts once against the rate limit.
- `config.WithLatency` delays each driver call. `serve --latency` delays each request once.
- When a provider calls another provider, the call skips the interceptors. If S3 encrypts with a KMS key, an injected KMS outage does not reach S3.
- With nothing configured, a call goes almost straight to the provider.

A field of a provider, such as `aws.SQS`, is the generated `API` type. It wraps the `Mock` and runs the interceptors. The code is in `intercept_gen.go` next to the mock.

## Long-running operations

Some cloud calls return at once and hand out an operation to poll. CloudEmu does the work right away and keeps a record of the operation, so polling works as the SDK expects.

You mark the provider method and write a small function that describes the operation. This is Compute on OCI:

```go
//cloudemu:operation workrequest
func (m *Mock) CreateVolume(ctx context.Context, cfg driver.VolumeConfig) (*driver.VolumeInfo, error)

func (m *Mock) createVolumeOperation(_ context.Context, _ driver.VolumeConfig, out *driver.VolumeInfo) (opdriver.Start, bool)
```

`go generate ./...` connects the two. After a call that succeeded, the record goes into `providers/operations`, and the handler writes it in the format of its cloud. A call that failed leaves no record. The describe function can return false for a call that the real cloud answers without an operation.

GCP, Azure and OCI share this code, and each provider has its own records. They are part of a snapshot. Old ones go first when there are too many: GCP keeps 1,000 per parent, OCI 1,000 per compartment and Azure 50,000 in total.

## The factory

`cloudemu.NewAWS()` and its siblings call the factory of the cloud, `providers/<cloud>/<cloud>.go`. It reads the options, creates every service and connects the ones that work together:

```go
p.EC2.SetMonitoring(p.CloudWatch.Mock)
```

With this line a new instance shows up in CloudWatch with metrics. SNS delivers to SQS and S3 events reach Lambda in the same way. The connection uses the `.Mock` inside the API, so a call between services does not run the interceptors a second time.

Each service field has a tag, such as `snapshot:"sqs"`. It is the name of the service in a saved state, so you can rename the field and old snapshots still load. A global AWS service, such as IAM or Route 53, has `,global` in its tag. It is saved once, and all the others once per region.

## State

Only providers keep state. They keep it in `memstore.Store[V]`, a map that is safe to use from several goroutines. So a reset can throw everything away, and a snapshot can save everything.

A service with state implements `Snapshot` and `Restore`. When you add a field to a provider, ask what should happen to it after a restart. If it should come back, add it to the snapshot. A test fails for a field that is not saved until you write down why. If you change or remove something that is already saved, older files no longer fit, so raise `FormatVersion` in `persist` and follow the steps at the top of `cmd/cloudemu/golden_state_test.go`. [persistence.md](persistence.md) describes what a snapshot holds from the user's side.

A restore builds new providers next to the running ones, loads the snapshot into them and swaps them in at the end. If anything goes wrong before that, the old ones keep running. Reset, rewind and the start with `--persist` work the same way.

## Locks

Requests come in on many goroutines. `Store` protects its own map, but not what a pointer in it points to. If you keep a `Store[*queue]` and change a field of the queue, protect that field yourself:

- Use `Store.Update` or `Store.Mutate`. They run your function while the store is locked.
- Or give the struct its own mutex and hold it for every read and write.

This is wrong, even though the race detector says nothing:

```go
v, _ := store.Get(key)
v.Count++
store.Set(key, v)
```

Two callers can read the same value, and the second one overwrites the first.

Finish a new value before you put it into the store, and return copies to the caller.

Never hold a lock while you call something else:

- **Another service.** It may call back and wait for your lock. Put the call in `lifecycle.Defer(ctx, func(ctx context.Context) { ... })`. It runs when the driver call is over and the locks are free.
- **A real engine.** Starting a database takes seconds. Hold the resource's key in `idempotency.Keys` instead, so only calls for the same resource wait. Check under the lock, call the engine without it, then take the lock again to save the result.
- **The network.** Send the work to a background pool.

## Time and background work

Take the time from `config.Clock`, not from `time.Now`. Tests use a fake clock and move it by hand.

Work that goes on after the response, such as a webhook, runs on a pool from `internal/lifecycle`. The service owns the pool and stops it in its `Close`. A reset or a restore closes the old providers, so nothing of the old state keeps running. Don't start a goroutine with `go` in a provider or a handler.

Work that depends on time, such as checking alarms, implements `config.Tickable`. `serve` calls it once a second unless you change `--tick-interval`. Metrics are published first and alarms are checked after that, so an alarm sees the metrics of the same tick.

Requests that leave the process go through `internal/outbound`.

### Waiting inside a request

A snapshot has to show one moment. To take it, `serve` lets the running requests finish, holds new ones back for an instant and freezes the state. A request that waits for a long time would block that.

So a request steps aside while it waits. We call that parking. It happens by itself while the body is read, after the first 64 KiB of a response, after a flush, and in `internal/outbound`. If your code waits before it writes anything, like an SQS long poll, call `snapshot.Park(ctx)` first. Finish your state changes before you park, and never park while you hold a lock.

## Real engines

By default everything stays in memory. An option such as `config.WithDatabaseEngine` puts something real behind one part of a service: a database, a cache, a function runtime, containers, or files on disk for objects. The code is in the modules `contrib/realengine` and `contrib/dockerengine`.

In Go you own the engine you pass in, and you close it. `serve` closes its engines itself. See [real-engines.md](real-engines.md).

## Features that read several services

A few packages read more than one service. They use only the driver interfaces, so they work for every cloud.

- `features/topology` answers whether one machine can reach another. It reads compute, networking and DNS. See [Can A reach B?](features.md#can-a-reach-b).
- `services/resourcediscovery` lists everything a provider holds. AWS Resource Explorer, Azure Resource Graph, GCP Cloud Asset and `cloudemu cost` use it.

## Kubernetes and OCI

The Kubernetes API behind EKS, AKS, GKE and OpenShift clusters is one engine for all clouds, `providers/kubernetes`. Its HTTP side is `server/kubernetes`, which runs the same pipeline. See [kubernetes.md](kubernetes.md) for what it can do.

OCI is not finished. It is built like the other clouds, one service at a time. A field of `providers/oci.Provider` whose service does not exist yet is `nil`. Resource discovery does not return native OCIDs yet. The [coverage pages](coverage/README.md) list what exists, for OCI and for every other cloud.

## Package map

**What every service uses.** `config` has the options of a provider, the `Clock` and the `FakeClock`. `errors` has the error codes, such as `NotFound` and `AlreadyExists`. Most files import it as `cerrors`. State is in an `internal/memstore`, and `internal/idgen` makes ARNs, Azure resource ids, GCP links and OCIDs. Lists get their page tokens from `internal/pagination`, and `internal/statemachine` knows the states of a virtual machine.

**Slow and outgoing work.** `internal/lifecycle` runs background work and deferred calls. `internal/outbound` makes the HTTP requests that leave the process. `providers/operations` keeps the records of long-running operations.

**The server.** `server` has the pipeline, the router and `Gates`. `server/wire` has the formats of each cloud: AWS query and JSON, Azure ARM, GCP REST and OCI REST. `server/serverkit` has the listeners, TLS, and the saving and restoring for `serve`.

**Saving.** `persist` saves and restores the state, and `seed` loads fixtures. `internal/snapshot` is what a service implements to be saved.

**Extras.** `features/` has the interceptors, `topology`, record and replay (`vcr`) and named states (`timetravel`). `services/cost` and `services/pricing` have the price tables and the cost estimate.

[STRUCTURE.md](STRUCTURE.md) has the naming rules and the full layout.

## When a guard test fails

Many of the rules on this page are checked by tests whose names start with `TestGuard`. The message says what is wrong and usually how to fix it. The full list of rules, together with the known problems and the gaps we left on purpose, is in [architecture-rules.md](architecture-rules.md).

[Testing like a real user](contributing/testing.md) explains the tests that run real SDKs, CLIs and Terraform.
