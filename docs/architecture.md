# How CloudEmu works

CloudEmu pretends to be a cloud. Your app sends the same requests it would send to AWS, Azure, Google Cloud or OCI, and CloudEmu answers them from memory.

This page is for people and AI agents who change the code. It explains the parts, the rules they follow and where your change belongs.

```
   Your app, CLI or Terraform             Your Go code
              |                                |
              | HTTP                           |
              v                                |
     +------------------+                      |
  1  |     Listener     |  opens the ports     |
     +------------------+                      |
              |                                |
              v                                |
     +------------------+                      |
  2  |      Router      |  which service       |
     |                  |  is this for?        |
     +------------------+                      |
              |                                |
              v                                |
     +------------------+                      |
  3  |      Gates       |  may this call       |
     |                  |  go on?              |
     +------------------+                      |
              |                                |
              v                                |
     +------------------+                      |
  4  | Handler + codec  |  turns HTTP into     |
     |                  |  a Go call           |
     +------------------+                      |
              |                                |
              +---------------+----------------+
                              |
                              v
                    +------------------+
  5                 |      Driver      |  the list of things a service can do
                    +------------------+
                              |
                              v
                    +------------------+
  6                 |   Interceptors   |  record, slow down or fail a call
                    +------------------+
                              |
                              v
                    +------------------+
  7                 |     Provider     |  does what the real service does
                    +------------------+
                              |
                              v
                    +------------------+
  8                 |     Storage      |  buckets, queues, machines, ...
                    +------------------+
```

The answer goes back the same way, from the bottom to the top.

## Follow one call

Your app creates an SQS queue with the normal AWS SDK, pointed at `http://localhost:4566`.

1. **The listener** takes the request on port 4566, the port for AWS.
2. **The router** sees that the request is for SQS and picks the SQS handler.
3. **The gates** check the call. With `--enforce-auth` this is where a wrong key or a missing permission is refused.
4. **The handler** reads the request and calls a Go function, `CreateQueue`.
5. **The driver** says what `CreateQueue` takes and what it returns.
6. **The interceptors** let the call through. If your test asked for a slow or broken cloud, it happens here.
7. **The provider** checks the name and creates the queue.
8. **The storage** remembers it.

On the way back, the handler writes the answer the way AWS writes it. The SDK can't tell the difference.

Go code that uses CloudEmu as a library starts at step 5. From there on it's the same code, so both ways give the same result.

## The layers

Each layer has one job. If you know the job, you know what belongs in it and what doesn't.

**1. Listener**, in `cmd/cloudemu/` and `server/serverkit/`. It starts CloudEmu, opens one port for each cloud and sets up HTTPS where a cloud needs it. It also loads and saves the state and serves the `/_cloudemu` pages, such as reset and health. It doesn't know what a request means.

**2. Router**, in `server/router.go`. Every handler tells the router which requests are its own, by path, host or header. The router compares the request with that list and picks one handler. If nobody wants the request, the caller gets a "not implemented" error.

**3. Gates**, in `server/pipeline.go` and `server/<cloud>/gates.go`. These are the checks that are the same for every service of a cloud: who is calling, are they allowed, does the project exist. The first file has the order of the checks, the second one says how a cloud does them. The gates also write the activity log, such as CloudTrail.

**4. Handler and codec**, in `server/<cloud>/<service>/` and `server/wire/`. The handler translates between HTTP and Go. The codec knows a format that many services share, such as the XML of EC2 or the JSON of Azure, so a handler doesn't have to write it again. A handler keeps no data and makes no decisions.

**5. Driver**, in `services/<service>/driver/`. A Go interface: the list of things a service can do. It has no code that does the work. The handler calls it and the provider implements it. SQS, Service Bus and Pub/Sub share one driver, so the same Go code works with all three.

**6. Interceptors**, in `features/`. They stand between the driver and the provider and see every call. They can record it, count it, delay it, limit it or make it fail. They work the same for all services, so no service has code for this.

**7. Provider**, in `providers/<cloud>/<service>/`. The service itself. All the rules live here: which names are allowed, what the default values are, when a delete is refused. When something happens in one service that another one should notice, such as a file in S3 that starts a Lambda, the provider passes it on. It has never heard of HTTP.

**8. Storage**, in `internal/memstore/`. A map in memory that many calls can use at the same time. Every provider has its own, and nobody else touches it. `persist/` writes all of it to a file when you ask for it and reads it back later.

One more thing can sit next to the storage. If you want a real Postgres or Redis, or your function code to really run, the provider starts a **real engine** from `contrib/`. Without one, everything stays in memory.

Something has to put these pieces together. That's **the factory**, `providers/<cloud>/<cloud>.go`. It creates all services of a cloud, connects the ones that talk to each other and puts the interceptors in front.

S3 as an example:

```
services/storage/driver/    what a storage service can do
providers/aws/s3/           how S3 behaves, and the buckets
server/aws/s3/              how S3 talks over HTTP
```

Every service follows this pattern. Know one and you can find your way around the others.

## What the gates check

Before a handler sees a request, the request passes these checks. The first one that fails sends the answer, in the format of the service you called.

```
   request
      |
      v
   Who are you?  ........  only with --enforce-auth
      |
      v
   Is it well formed?  ..  Azure wants an api-version
      |
      v
   Where does it belong?   region, subscription, project or compartment
      |
      v
   Are you allowed?  ....  IAM policies, on AWS, only with --enforce-auth
      |
      v
   Does the place exist?   Azure resource group, Google Cloud project
      |
      v
   Is it locked?  .......  Azure management locks
      |
      v
   handler
```

## The rules

These rules hold in every cloud. Tests check them on each pull request.

**Only providers keep data.** Create a bucket and the S3 provider remembers it. The server, the handlers and the interceptors remember nothing. That's why a reset can empty everything and a snapshot can save everything.

**Handlers only translate.** Checks, default values and "not found" belong in the provider. Go code never passes through a handler, so a rule in there would be missing for half of our users. Some older handlers still have rules in them. Please don't copy those.

**Providers don't know HTTP.** They return an error such as `NotFound`, and the handler turns it into the 404 of its cloud.

**Every call takes the same way.** A handler reaches a service through its driver, never through the provider. The interceptors run once for each call.

**No silent surprises.** A request we don't support gets a "not implemented" error in the format of its cloud. It never ends up in some other operation.

**Drivers only grow.** Add a method whenever you need one. Changing or removing one breaks somebody's code.

**Write it once.** What two clouds need goes into shared code.

**Data survives a restart.** When you add a field to a provider, add it to its snapshot too. If it shouldn't be saved, say why in the code.

**Time comes from `config.Clock`.** Tests move that clock by hand, so nobody waits five minutes for a timeout.

**Background work ends.** Start it with `internal/lifecycle`, and it stops when CloudEmu stops or is reset.

If a test tells you that you broke a rule, change your code. If you think the rule is wrong, open an issue and let's talk about it. The tests keep their own lists in [internal/archguard](../internal/archguard/RULES.md). You don't need to read them.

## Where does my change go?

- The answer looks wrong, such as a field name or a status code: **the handler**.
- CloudEmu behaves differently from the real cloud: **the provider**.
- An operation is missing: **the driver**, then the provider, then the handler.
- It should happen on every call of every service: **an interceptor**.
- Every service of a cloud should refuse something in the same way: **the gates**.
- One service should react to another: **the provider**, and **the factory** connects the two.

## Add an operation

Say SQS had no `PurgeQueue` yet.

**1. Add it to the driver**, `services/messagequeue/driver/driver.go`:

```go
PurgeQueue(ctx context.Context, queue string) error
```

**2. Write it in the provider**, `providers/aws/sqs`. This is where it fails if the queue isn't there:

```go
func (m *Mock) PurgeQueue(_ context.Context, queue string) error {
	qd, ok := m.accessQueue(queue)
	if !ok {
		return errors.Newf(errors.NotFound, "queue %q not found", queue)
	}
	// drop the messages of qd
}
```

Service Bus and Pub/Sub share this driver, so they need the method too.

**3. Run `go generate ./...`.** It writes the interceptor code and the coverage pages. Commit what it changes and never edit those files by hand.

**4. Call it from the handler**, `server/aws/sqs`:

```go
if err := h.mq.PurgeQueue(r.Context(), req.QueueURL); err != nil {
	writeErr(w, err)
	return
}
```

**5. Test it twice.** One test for the provider, and one that calls the handler with the real AWS SDK. If Terraform uses the operation, add it to a fixture in `contrib/terraform` as well.

A whole new service goes the same way. You also create it in the factory and add its handler to the list in `server/<cloud>/<cloud>.go`. For OCI, read [these notes](contributing/oci.md) first.

## Names

In `services/`, use a word that fits every cloud: `storage`, `compute`, `messagequeue`. In `providers/` and `server/`, use the name people know in that cloud: `s3`, `blobstorage`, `gcs`. Don't repeat the cloud, so `providers/azure/cache` and not `azurecache`.

Files are in `snake_case` and named after what they do. A feature has the same file name in every layer: `elastic_ip.go` in the provider, `elastic_ip.go` in the handler, and `elastic_ip_test.go` next to each. Names like `misc.go` or `common.go` say nothing and aren't allowed.

Please don't add folders to the root. Here is what's in there:

```
cmd/          the cloudemu command
server/       the HTTP side
services/     the drivers
providers/    the clouds and their data
features/     failures, delays, recording, "can A reach B?"
persist/      saving and loading        seed/      test data
config/       options and the clock     errors/    error codes
internal/     helpers shared by all of the above
contrib/      Terraform, Testcontainers, real engines
docs/         these pages               examples/  small programs
```

## Locks

Many requests run at the same time, so two of them may change the same queue. `memstore.Store` protects its own map, but this is still wrong:

```go
v, _ := store.Get(key)
v.Count++
store.Set(key, v)
```

Two callers read the same value, and one of the changes is lost. Use `store.Update`, which runs your function while the store is locked. Return copies to the caller.

Don't call another service while you hold a lock. It may call you back and wait forever. `lifecycle.Defer` runs such a call after your locks are free.

## Tests

Put a test next to the code it checks. Tests that use the finished program with real SDKs, command-line tools and Terraform have [a page of their own](contributing/testing.md).
