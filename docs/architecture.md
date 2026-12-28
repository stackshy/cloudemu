# Architecture

CloudEmu pretends to be a cloud. Your app sends the same requests it would send to AWS, Azure, Google Cloud or OCI, and CloudEmu answers them from memory. This page shows how that works.

```
   Your app, CLI or Terraform             Your Go code
              |                                |
              | HTTP                           |
              v                                |
     +------------------+                      |
     |      Server      |  finds the service   |
     |                  |  and checks the call |
     +------------------+                      |
              |                                |
              v                                |
     +------------------+                      |
     |     Handler      |  turns HTTP into     |
     |                  |  a Go call           |
     +------------------+                      |
              |                                |
              +---------------+----------------+
                              |
                              v
                    +------------------+
                    |   Interceptors   |  record, slow down or fail a call
                    +------------------+
                              |
                              v
                    +------------------+
                    |     Provider     |  does what the real service does
                    +------------------+
                              |
                              v
                    +------------------+
                    |      Memory      |  buckets, queues, machines, ...
                    +------------------+
```

## One call, step by step

Your app creates an SQS queue with the normal AWS SDK, pointed at `http://localhost:4566`.

1. **The server** sees that the request is for SQS and passes it to the SQS handler.
2. **The handler** reads the request and calls a Go function, `CreateQueue`.
3. **The interceptors** let the call through. If you asked for a slow or broken cloud in your test, this is where it happens.
4. **The provider** checks the name, creates the queue and keeps it in memory.
5. **The handler** writes the answer in the format of AWS, so the SDK can't tell the difference.

Go code that uses CloudEmu as a library skips the first two steps. The rest is the same code, so both ways give the same result.

## Who does what

**The server** finds the handler and does the checks that every service needs. It doesn't know any single service. Its code is in `server/`.

**A handler** translates between HTTP and Go. It decides nothing and keeps no data. You find it in `server/<cloud>/<service>`.

**A driver** is a Go interface that lists what a service can do, without any code that does it. It's in `services/<service>/driver`.

**The interceptors** act on every call, whatever the service: they record it, delay it or make it fail. They're in `features/`.

**A provider** follows the rules of the real service and keeps the data. It knows nothing about HTTP. It's in `providers/<cloud>/<service>`.

Some older handlers still make decisions of their own. Please don't add more: Go code skips the handler, so it would miss them.

The driver is not in the picture because it is only an agreement: the handler calls it and the provider fulfils it. SQS, Service Bus and Pub/Sub share one, so the same Go code can work with all three.

## Where does my change go?

- The answer looks wrong on the wire, such as a field name or a status code: **the handler**.
- CloudEmu behaves differently from the real cloud: **the provider**.
- A service lacks an operation: **the driver** first, then the provider, then the handler.
- It should happen on every call of every service: **an interceptor**.

## Read more

- [Architecture details](architecture-details.md): how to add an operation step by step, and how saving, locks and background work are done
- [Structure and naming](STRUCTURE.md): where files go and what they are called
- [Architecture rules](architecture-rules.md): what the tests check, for when one of them fails
- [Testing like a real user](contributing/testing.md): the tests with real SDKs, CLIs and Terraform
