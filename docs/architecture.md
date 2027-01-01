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

## The layers, with one example

Each layer has one job. To see what that means, we follow one call through all of them. Somebody creates a queue with the normal AWS command-line tool:

```bash
aws --endpoint-url http://localhost:4566 sqs create-queue \
  --queue-name orders --attributes VisibilityTimeout=60
```

This is what the tool sends, without the headers we don't need here:

```
POST / HTTP/1.1
Host: localhost:4566
X-Amz-Target: AmazonSQS.CreateQueue
Authorization: AWS4-HMAC-SHA256 Credential=test/20261229/us-east-1/sqs/aws4_request, ...

{"QueueName": "orders", "Attributes": {"VisibilityTimeout": "60"}}
```

### 1. Listener

*The front door.* It lives in `cmd/cloudemu/` and `server/serverkit/`.

It starts CloudEmu, opens one port for each cloud you start and one for Kubernetes, and sets up HTTPS where it's needed. It also loads and saves the state, and answers the `/_cloudemu` pages such as reset and health. If you start it with `--latency`, it's also where every request waits.

**In the example:** the request arrives on port 4566. That's the AWS port, so it goes to the AWS server.

**Doesn't belong here:** anything about a single service. The listener doesn't know what a queue is.

### 2. Router

*The receptionist.* It lives in `server/router.go`.

Every handler tells the router which requests are its own, for example by path, host or header. The router looks for the best match and picks one handler.

**In the example:** the SQS handler has asked for every request whose `X-Amz-Target` starts with `AmazonSQS.`. This one does, so SQS gets it.

**If nobody wants the request**, the caller gets a "not implemented" error. It's never passed to a service that only looks similar.

### 3. Gates

*The security check.* The order of the checks is in `server/pipeline.go`. How a cloud does them is in `server/<cloud>/gates.go`.

These checks are the same for every service of a cloud: who is calling, which region or project is meant, is the caller allowed. On AWS, Azure and Google Cloud the gates also write the activity log, such as CloudTrail.

**In the example:** the gates read `us-east-1` from the `Authorization` header, so the queue will be created in that region. With `--enforce-auth` they also check the signature and ask IAM if this user may call `sqs:CreateQueue`.

**Doesn't belong here:** rules of one service, such as how long a queue name may be.

### 4. Handler and codec

*The translator.* Handlers live in `server/<cloud>/<service>/`, codecs in `server/wire/`.

The handler turns the HTTP request into a Go call, and the result into an HTTP answer. The codec knows a format that many services share, such as the JSON of AWS or the errors of Azure, so a handler doesn't have to write it again.

**In the example:** the handler reads the JSON and turns the text `"60"` into the number 60. Then it calls the driver, shortened here:

```go
info, err := h.mq.CreateQueue(r.Context(), driver.QueueConfig{
	Name:              "orders",
	VisibilityTimeout: 60,
})
```

**Doesn't belong here:** data and decisions. The handler doesn't check the name. It doesn't even know if the queue exists already.

### 5. Driver

*The contract.* It lives in `services/<service>/driver/`.

A driver is a Go interface: the list of things a service can do, and what goes in and out. It does no work itself. SQS, Service Bus and Pub/Sub share one driver, so the same Go code works with all three.

**In the example:** this line is all the handler needs to create a queue:

```go
CreateQueue(ctx context.Context, config QueueConfig) (*QueueInfo, error)
```

**This is where Go code comes in.** If you use CloudEmu as a library, you call `cloud.SQS.CreateQueue(...)` yourself. Layers 1 to 4 are skipped, and from here on everything is the same.

### 6. Interceptors

*The person with the remote control.* They live in `features/`.

They stand in front of the provider and see every call that comes from a handler or from your Go code. What one service sends to another inside CloudEmu doesn't pass them. They can record it, count it, delay it, limit it or make it fail. They work the same for all services, so no service has code for this.

**In the example:** nothing is switched on, so the call goes straight through. Had your test asked for an SQS outage, the call would end here with an error. The provider would never see it, and there would be no queue.

**Doesn't belong here:** what a service does. An interceptor can stop a call, but it can't create a queue.

### 7. Provider

*The service itself.* It lives in `providers/<cloud>/<service>/`.

All the rules are here: which names are allowed, what the default values are, when a delete is refused. If you want to know how CloudEmu behaves, read the provider.

**In the example:** the SQS provider does what the real SQS does.

- It checks the name. `orders` is fine, `my orders` is not.
- It looks if there is a queue with this name. The same queue again is fine, one with other settings is an error.
- It fills in what the caller left out. Messages are kept for four days, because that's the default on AWS.
- It makes the address and the ARN, `arn:aws:sqs:us-east-1:000000000000:orders`. In Go code the account is `123456789012` unless you set another one.

Providers also tell each other what happened. A file in S3 can put a message into this queue, and the message can start a Lambda function.

**Doesn't belong here:** HTTP. The provider returns "invalid argument" and not "400".

### 8. Storage

*The shelf.* It lives in `internal/memstore/`.

A map in memory that many calls can use at the same time. Every provider has its own, and nobody else touches it. `persist/` can write all of them to a file and read them back later.

**In the example:** one line puts the queue on the shelf:

```go
m.queues.Set(url, qd)
```

**Doesn't belong here:** rules. The storage keeps what it's given.

### And back again

The provider returns the new queue. The handler writes it the way AWS writes it, and the tool prints it:

```json
{
    "QueueUrl": "http://localhost:4566/000000000000/orders"
}
```

The tool can't tell that this wasn't AWS.

### When something goes wrong

The layer that finds the problem stops the call. The layers below never see it. With the same command:

- An operation CloudEmu doesn't know: **the handler** says so, or **the router** if no service wants the request.
- A wrong key, with `--enforce-auth`: **the gates** refuse it.
- An outage your test asked for: **an interceptor** makes the call fail.
- The name `my orders`: **the provider** says no, and the handler turns that into the error AWS sends:

```
HTTP/1.1 400 Bad Request

{"__type": "InvalidParameterValue",
 "Message": "Can only include alphanumeric characters, hyphens, or underscores. 1 to 80 in length"}
```

### Two more helpers

**The factory**, `providers/<cloud>/<cloud>.go`, puts the pieces together when CloudEmu starts. It creates all services of a cloud, connects the ones that talk to each other and puts the interceptors in front.

**Real engines**, in `contrib/`, are for when memory isn't enough. If you want a real Postgres or Redis, or your function code to really run, you give CloudEmu an engine and the provider uses it. The normal `cloudemu` program has none, the `engines` Docker image does. Without an engine, everything stays in memory.

## One service, three folders

You will mostly work in three of these layers, and each has a folder for the service. For S3:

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
   Who are you?  ........  mostly with --enforce-auth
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
   Does the place exist?   resource group, project or compartment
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

**Handlers only translate.** Checks, default values and "not found" belong in the provider. Go code never passes through a handler, so a rule in there would be missing for half of our users. Some older handlers still have rules in them. Please don't copy those. [Is it a rule or the format?](#is-it-a-rule-or-the-format) helps when you aren't sure.

**Providers don't know HTTP.** They return an error such as `NotFound`, and the handler turns it into the 404 of its cloud.

**Every call takes the same way.** A handler reaches a service through its driver, never through the provider. The interceptors run once for each call.

**One request is one operation.** The handler makes one driver call, and that call does all of it or nothing. If a handler deletes the old route and then adds the new one, a mistake in the second step leaves the user without a route.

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

## Is it a rule or the format?

This is the mistake we see most. Ask yourself: if a Go program calls the provider directly, does it get the same answer? If not, the code is in the wrong layer.

These are about the format, so they stay in the handler:

- The JSON is broken, or a number is not a number.
- A part of the path is missing, or a page token can't be read.
- Nobody knows this operation.

These are rules, so they belong in the provider:

- A name is missing, too long or has a wrong character.
- The caller left something out and the cloud fills it in.
- The thing doesn't exist, exists already, is still in use or is in the wrong state.
- Two things are wrong, and one error has to come first.
- A new resource gets its id, its key or its time.

Watch out for a few that look right:

- **A check beside the operation.** If the provider has a `ValidateQueue` and only the handler calls it, Go code still skips it. `CreateQueue` itself has to check.
- **Look first, then change.** A handler that reads a queue, checks its state and then updates it leaves a gap: another request can come in between. The provider does all of it under its lock.
- **A default on the way out.** If the provider returns nothing and the handler writes `STANDARD`, Go code sees nothing.
- **A setting hidden in a tag.** Sooner or later it shows up in somebody's list of tags. Give it a field in the driver.
- **A rule of one cloud in a shared driver.** What Google refuses may be a fine name on AWS. The rule goes into Google's provider.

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
