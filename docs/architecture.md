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

The driver is not in the picture because it is only an agreement: the handler calls it and the provider fulfils it. SQS, Service Bus and Pub/Sub share one, so the same Go code can work with all three.

## Where does my change go?

- The answer looks wrong on the wire, such as a field name or a status code: **the handler**.
- CloudEmu behaves differently from the real cloud: **the provider**.
- A service lacks an operation: **the driver** first, then the provider, then the handler.
- It should happen on every call of every service: **an interceptor**.

## The rules

These rules hold for every cloud and every service. Tests check them on each pull request.

**Each part keeps to its job**

- Only providers keep data. The server, the handlers and the interceptors keep none.
- Handlers only translate. Checks, default values and "not found" errors belong in the provider, so Go code gets them too. Some older handlers still do more. Don't copy them.
- Providers know nothing about HTTP. They return a plain error, and the handler turns it into the answer of the cloud.
- A handler reaches a service only through its driver, never through the provider itself.

**Every call takes the same way**

- Every request passes the same checks of the server, such as sign-in and locks. A handler never does them itself.
- Every call to a driver runs through the interceptors once, from HTTP and from Go alike.
- A request CloudEmu doesn't support gets a clear "not implemented" error in the format of its cloud. It never ends up in another operation.

**Things are built once**

- What several clouds need is written once and shared, not copied for each cloud.
- A driver only grows. You can add a method, but not change or remove one.
- Files and folders follow [Structure and naming](STRUCTURE.md).

**State is safe**

- What a provider keeps survives saving and loading. If something should not, the code says why.
- Time comes from the clock in `config`, so tests can move it.
- Background work stops when CloudEmu stops or is reset.

**Checks stay strict**

- Nobody removes or weakens a test to get a pull request through.
- If a rule stops you, change the code. If you think the rule is wrong, open an issue.

## Read more

- [Architecture details](architecture-details.md): how to add an operation step by step, and how saving, locks and background work are done
- [Structure and naming](STRUCTURE.md): where files go and what they are called
- [Testing like a real user](contributing/testing.md): the tests with real SDKs, CLIs and Terraform

The tests keep their own lists in [internal/archguard/RULES.md](../internal/archguard/RULES.md). You don't need to read that file.
