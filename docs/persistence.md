# Persistence (snapshot & restore)

CloudEmu keeps all state in memory. By default, everything you create is lost
when the process exits, and `/_cloudemu/reset` empties it. Persistence is opt-in:
CloudEmu doesn't write to disk unless you ask it to. When you do, it saves the
whole emulator and can restore it into a fresh instance.

Two things to know about it:

- It covers every service that holds state, in AWS, Azure, GCP and OCI.
- It keeps IDs. Resource IDs and the ID references between resources (e.g. an
  instance's subnet/VPC, a secret's KMS key) are written as-is, so clients see the
  same resources after a restore. A restored EC2 instance keeps its original `i-…`
  ID.

A snapshot is one JSON file, a bundle, that covers every provider plus the shared
Kubernetes data plane. [Bundle format](#bundle-format) has its layout. It is one
long line; `jq . snapshot.json` makes it readable, and such a copy still loads.
`--persist` keeps the same state in a [state directory](#state-directory) instead,
so a save writes only what changed.

## Which surface should I use?

| You want to… | Use |
|--------------|-----|
| Keep resources across a background-server `stop`→`start` | `cloudemu start --persist` |
| Capture/name/switch between multiple states on a running server | `cloudemu snapshot save`/`load`/`list`/`delete` |
| Export or replace the whole state over HTTP | `GET`/`POST /_cloudemu/snapshot` |
| Save / rewind / fork named states over HTTP (time travel) | `POST /_cloudemu/snapshot/{name}` · `…/{name}/rewind` · `…/{from}/fork/{to}` |
| Save/restore state from Go code | the [`persist`](https://pkg.go.dev/github.com/stackshy/cloudemu/v2/persist) package |

## `--persist` (always-on durability)

With `--persist`, the background server keeps your resources across a
`stop`→`start` cycle and across a crash:

```sh
cloudemu start --persist          # save periodically + on stop, restore on start
# create buckets / tables / instances / secrets …
cloudemu stop                     # writes <run-dir>/snapshot.json and snapshot.json.d/
cloudemu start --persist          # your resources are back, same IDs
cloudemu delete                   # also removes the saved state
```

`start` manages the path for you. For the foreground server you must
give the path:

```sh
cloudemu serve --persist --state-file ./state.json
cloudemu serve --persist --state-file ./state.json --persist-metadata-only  # skip object bodies
```

In Docker, keep the state file in a named volume at `/data`. The image user owns
`/data`, so the state survives `docker rm` and the next `docker run` with the
same volume restores it:

```sh
docker run -p 4566:4566 -v cloudemu-data:/data ghcr.io/stackshy/cloudemu:latest \
  serve --host 0.0.0.0 --persist --state-file /data/state.json
```

To keep the state in a directory of the host instead (`-v "$PWD/state:/data"`), add
`--user "$(id -u):$(id -g)"`. The user of the image has the id 65532 and may not
write to your directories; without `--user`, serve then stops at start with
`permission denied`. Make the directory yourself first, because a missing one is
created by Docker for root.

Mount the directory, not the file: a state file that is a mount of its own cannot
be replaced, so serve refuses to start on it.

By default the saved state includes object bodies (an S3 object comes back with
its contents). `--persist-metadata-only` writes no new bodies, for a smaller
state; the objects without one come back empty until re-uploaded: size 0, with
the ETag and checksums of an empty object, in HEAD, GET and lists alike.
Databricks DBFS files and workspace notebooks and files come back empty the same way.
Bodies that an earlier run saved stay, as long as their objects are unchanged. The
parts of unfinished uploads do not.

### State directory

`--state-file` names a small manifest. The state is next to it, in the directory
`<state-file>.d`:

```text
state.json                                          the manifest: format cloudemu-state, version 6
state.json.d/segments/aws@us-east-1/s3.<hash>.json  the state of one service
state.json.d/bodies/sha256/ab/ab12...               the bytes of one object chunk
state.json.d/LOCK                                   held by the server that uses the state
```

The two belong together: move, copy or delete both. A symbolic link as
`--state-file` works; the directory is then next to the real file.

- A save writes the services that changed and the bodies that are new, and then
  replaces the manifest. Files no longer in use are removed after that. When
  nothing changed, it writes nothing. A large service that nobody uses costs next
  to nothing.
- One server uses a state at a time. A second one refuses to start. On a file
  system without locks serve warns and starts.
- When something else changes or removes the state file while serve runs, saves
  fail and leave it alone. `/_cloudemu/health` answers 503 until the file is
  back as it was.
- A run with fewer providers (`--providers aws`, `--k8s-port ""`) keeps the
  saved state of the others. It is there when they run again. A reset empties
  only the providers that run.
- The state file is no bundle. serve refuses to start on a bundle; load it with
  `cloudemu snapshot load` or `POST /_cloudemu/snapshot`. For a single file with
  the whole state use `cloudemu snapshot save` or `GET /_cloudemu/snapshot`.

### Save strategy (`--persist-strategy`, `--persist-interval`)

By default `--persist` saves in the background while the server runs. A `kill -9`,
panic, OOM or power loss then loses at most the changes since the last save, not
everything since boot. Choose when to save with `--persist-strategy` (env
`CLOUDEMU_PERSIST_STRATEGY`):

| Strategy | When it saves | Loss window on a hard crash |
|----------|---------------|-----------------------------|
| `scheduled` *(default)* | every `--persist-interval` (default `15s`) if state changed, plus on shutdown | ≤ interval |
| `on-request` | shortly after mutations settle, and at least once per second under a continuous write stream, plus on shutdown | ≤ ~1s |
| `on-shutdown` | only on graceful shutdown (the pre-1.x behavior) | everything since boot |
| `manual` | never automatically, only via `snapshot`/`POST /_cloudemu/snapshot` | everything not manually saved |

```sh
cloudemu serve --persist --state-file ./state.json                        # scheduled, 15s
cloudemu serve --persist --state-file ./state.json --persist-interval 5s  # scheduled, 5s
cloudemu serve --persist --state-file ./state.json --persist-strategy on-request
cloudemu serve --persist --state-file ./state.json --persist-strategy manual
```

The strategy flags only apply with `--persist` (a warning is printed if they are
set without it). `cloudemu serve` and the `cloudemu-server` binary (which bundles
the real engines) accept the same flags and env vars.

How saving works:

- Saves run in the background, so a client never waits for the disk. Only one save
  runs at a time. If the state changes during a save, the next one follows.
- Every snapshot shows one moment, across all clouds and Kubernetes. To take it, serve
  lets the running requests finish, holds new ones back for an instant, takes a view
  of the state, and then writes the files while requests go on. You never get a
  child without its parent.
- A request that only waits does not hold up a save. That includes a slow upload, an
  SQS long poll, a live stream, `kubectl exec` and a watch.
- If a request keeps the state busy for more than 1 second, the save is skipped and
  tried again later. `/_cloudemu/health` counts these in `skippedSaves`. On a stop
  serve keeps trying for up to 3 seconds.
- Reads can lead to a save too, because some APIs change state on a GET. If nothing
  changed, nothing is written.
- Background work, such as a webhook delivery, leads to a save when it ends, also when
  its request was over long before.
- Every save includes object bodies, as with LocalStack. With `--persist-metadata-only`
  no new bodies are written, and an object without a saved body comes back empty.

### What happens on stop

Ctrl-C, SIGTERM, `cloudemu stop` and `docker stop` all stop serve the same way:

1. It takes no new connections. SQS long polls, Step Functions `GetActivityTask`
   polls, Kubernetes watches, Kinesis subscriptions and Live Tail sessions end at
   once, as if their time was over. An upload that sends nothing for 2 s fails.
2. Other open requests may finish. With `--persist` they have
   `--shutdown-timeout` less 4 s (at most half of it is taken), so 6 s with the
   default of 10 s. Without a final save they have all of it. What is open then
   is cut off and serve exits non-zero.
3. It saves the state, also when requests were cut off. The save waits up to 3 s
   for writes that are still running. Once it writes, no timeout ends it.

With the defaults the save starts early enough for the 10 s that `docker stop`
gives a container. With a state so large that writing it takes longer than about
4 s, or with a larger `--shutdown-timeout`, give Docker more time too:
`docker stop -t 60`, or `stop_grace_period: 60s` in Compose.

### What a snapshot keeps

A snapshot has the state of every service in every cloud. That is more than the
resources you see in a list:

- **Data.** Objects and their versions, table rows, queue messages, log events,
  metrics and alarm states, secrets and keys with their versions.
- **Uploads that are not finished.** Multipart and resumable uploads to S3, Cloud
  Storage, Blob Storage and OCI, ECR layers and Cloud Functions sources.
- **Sign-in.** IAM keys, STS sessions, service account keys, OAuth tokens and the CA
  of the clusters. A credential you got before a restart works after it.
- **Counters and times.** No id is given out twice, a FIFO queue still knows recent
  duplicates, and a TTL ends when it would have ended.
- **Operations.** Long-running operations and Azure Resource Manager deployments.

Some things end with the process:

- open streams, watches and Live Tail sessions
- Firestore transactions that are still open
- a Cognito challenge between `InitiateAuth` and `RespondToAuthChallenge`, so the user
  has to sign in again
- deliveries that are on their way
- most client tokens, so a retry after a restart can create a second resource
- transient states: with `--async-settle`, a restored resource has reached its final state
- what a real engine holds: database rows, cache keys, and the files and logs of
  containers and VMs

### Long-running operations

A client that started an operation before a restart can still poll it afterwards, and
list it where the API has a list. This works for Azure, GCP and OCI work requests.
CloudEmu drops the oldest records when there are too many:

| Cloud | What stays |
|---|---|
| Azure | the newest 50,000 |
| GCP | the newest 1,000 of each parent, such as a location in a project |
| OCI | the newest 1,000 of each compartment |

### A state file serve cannot read or write

serve never replaces a state it cannot read. If the state file is not valid JSON,
is cut short, has another format version, is a directory or cannot be opened, or if
a file in the state directory is missing or has other bytes than were saved,
`serve --persist` (and `cloudemu start --persist`) stops at start with an error
that names the file and leaves everything as it is:

```text
cloudemu: restore persisted state: state file ./state.json: the state file is missing or empty, but /work/state.json.d holds saved data; nothing was changed: move or delete it and ./state.json.d to start empty
```

Move or delete both to start empty. The error says so only when that helps. For a
state that another server uses, or a directory that serve may not write to, it says
what to do instead. Without a state directory, a missing state
file or an empty one is a first run and starts empty.

A save that fails (a read-only or full disk, a missing directory) logs
`error: save state file <path>: <err>` every time it fails, and
`/_cloudemu/health` answers 503 until a save succeeds:

```json
{"status": "unhealthy", "stateFile": "./state.json", "error": "..."}
```

The state stays marked as changed, so the next save tries again. The files a
failed save wrote are removed at once, so on a full disk a smaller state still
fits later. If the save on
shutdown fails, serve exits non-zero.

A skipped save (see above) is not a failure at first. If the state stays unsaved for
three save intervals, and at least 30 seconds, serve logs an error once and health
answers 503 until a save succeeds.

### Crash-safe writes

A crash or a power loss never leaves half a save. serve writes the new files next to
the old ones and replaces the manifest last, after everything else is safely on disk.
Until then the manifest names the files of the save before. Files that a crash left
behind are removed at the next start.

### Kubernetes

What you create inside an EKS, AKS, GKE or OpenShift cluster is saved too:
namespaces, pods, deployments, services, config maps, secrets, custom resources and
the rest. The addresses, the certificate authority and the tokens stay the same, so a
kubeconfig from before the restart keeps working. A reset makes a new certificate
authority.

Watches don't resume. A restart closes the connection, and `kubectl` or an informer
then connects again and lists everything, as it does after any lost connection.

### vs LocalStack

LocalStack offers state persistence only in its paid tier. In CloudEmu it is
free. The strategies follow LocalStack's `SNAPSHOT_SAVE_STRATEGY`
(`SCHEDULED`/`ON_REQUEST`/`ON_SHUTDOWN`/`MANUAL`), so they should be familiar.

## Named snapshots (`snapshot save` / `load` / `list` / `delete`)

`--persist` keeps one state. Named snapshots let you save several states on a
running server and switch between them, similar to LocalStack's Cloud Pods:

```sh
cloudemu snapshot save baseline     # capture current state as "baseline"
# … run a destructive test …
cloudemu snapshot load baseline     # restore it, no restart needed
cloudemu snapshot list              # NAME  CREATED  PROVIDERS  SIZE
cloudemu snapshot delete baseline
```

Each snapshot is a JSON file under `~/.cloudemu/snapshots/<name>.json` (change
the directory with `--home`). You can read it and share it: copy the file
to a teammate and `snapshot load` gives them the same state. Names match
`[A-Za-z0-9._-]` (1 to 64 chars).

`save` writes what the server sends to a temp file and checks the whole bundle
while it arrives. The snapshot appears only when it is complete; a server that
stops halfway leaves nothing behind and `save` fails. `list` reads only the start
of each file, so it is quick for snapshots of any size.

`save` and `load` talk to the running server's control plane, so they need the
`--admin` plane (on by default). Any provider will do: they use the AWS, GCP or
OCI listener, or with only Azure running its HTTPS listener, trusting the
certificate `cloudemu start` has serve write to `~/.cloudemu/azure-cert.pem`. `list`
and `delete` are file operations and work without a server. `load`
replaces the whole state, so anything created since the snapshot is gone. A
snapshot that does not load prints every part that failed and changes nothing
(see [Restore policy](#restore-policy)).

## Restore policy

Every restore follows one rule: it applies completely or not at all. The start
with `--persist`, `POST /_cloudemu/snapshot`, `cloudemu snapshot load` and a time
travel `rewind` load the snapshot into fresh providers next to the running ones,
and swap them in only when all of it loaded.

These things make a restore fail, and the error lists each of them:

- a service that cannot read its part, for example because an object body is missing
  or damaged;
- a service key this build does not know;
- resources of a provider that is not running. Azure and GCP resources do not load
  into `--providers aws`, and clusters do not load into a server without the
  Kubernetes data plane. A section with no resources in it is fine. Only the start
  from a state file skips the sections of providers that are not running;
- a resource without the one it belongs to: an Azure resource whose resource group
  is missing, an EKS, AKS, ARO, GKE or ROSA cluster without its Kubernetes data
  plane, a leased GCP subnet IP without the resource that holds it. The error names
  both. A server without the Kubernetes data plane does not check the clusters.

`POST /_cloudemu/snapshot` and `rewind` then answer 400 and the running state is
what it was:

```json
{"error": "aws@us-east-1/sqs: ...", "failures": ["aws@us-east-1/sqs: ..."]}
```

At the start, serve exits non-zero and leaves the state file as it is.

A running provider without a section in the snapshot, and a service without a key
in it, start empty.

A section counts as empty when it has as many elements as a freshly started
provider. A changed value in a resource every account starts with, such as a renamed
tag value of the default VPC, does not add an element. It is not noticed, and it is
lost when the provider is not running.

During the swap, requests wait. A restore, a rewind and a reset first wait up to
5 seconds for running requests to end. If one is still busy after that, they answer 503
with `Retry-After: 1`, name it, and change nothing. After the swap they stop the
background work of the old state, empty the real engines and start the
[engine-backed resources](real-engines.md#restore-and-restart) of the new state, for
at most `--shutdown-timeout`. What fails or takes longer is logged and listed under
`warnings` in the answer:

```json
{"status": "restored", "warnings": ["the engines were not emptied: ..."]}
```

## Admin endpoint (`/_cloudemu/snapshot`)

The same feature is available over HTTP. Like `reset`, it acts on every provider
at once, so a call to any provider port covers the whole emulator:

```sh
# export the whole-emulator state as JSON
curl http://127.0.0.1:4566/_cloudemu/snapshot > state.json

# replace the whole-emulator state from a JSON document
curl -X POST http://127.0.0.1:4566/_cloudemu/snapshot -T state.json
```

Both directions stream, so the size has no limit and a big state needs little
memory beyond itself. An export that fails halfway breaks the connection, and
the file then lacks its end and does not load. `?name=baseline` puts the name, the
time and the CloudEmu version in the `meta` section.

Both return `501` when the server is started with `--admin=false`. The export includes secret values such as IAM secret
access keys, so under `--enforce-auth` both directions (and the named snapshots
below) need `-H "Authorization: Bearer $CLOUDEMU_ADMIN_TOKEN"` and return `401`
without it. See the control-plane section of
[standalone-server.md](standalone-server.md#resetting-state-between-tests-_cloudemu)
for the related `reset`/`seed` endpoints.

An export, and a save of a named snapshot below, answers `503` with
`Retry-After: 1` when a request keeps the state busy for more than 1 s; the body
names the request. `cloudemu snapshot save` tries again up to three times.

### Time travel (`/_cloudemu/snapshot/{name}`)

The named-snapshot registry (`server/serverkit/timetravel.go`) adds save, rewind
and fork on top of the same capture/restore. It is exposed over HTTP, so any
client can use it, not only the `cloudemu snapshot` CLI:

```sh
curl -X POST   http://127.0.0.1:4566/_cloudemu/snapshot/baseline           # save current state as "baseline"
curl -X POST   http://127.0.0.1:4566/_cloudemu/snapshot/baseline/rewind    # restore it
curl -X POST   http://127.0.0.1:4566/_cloudemu/snapshot/baseline/fork/exp  # branch it to a new name
curl -X DELETE http://127.0.0.1:4566/_cloudemu/snapshot/exp                # drop a saved state
```

`rewind` replaces the running state with the named checkpoint (the same as
`snapshot load`). `fork` gives a checkpoint a second name, so you can
start several experiments from one baseline. Like the endpoints above, these need
the `--admin` plane.

## Go API (`persist` package)

In-process Go code can call the same functions directly. Each provider exposes
`SnapshotServices()`, which returns the services that can snapshot themselves,
keyed by the `snapshot:"<key>"` struct tag on each provider field. It returns an
error when a service field has no tag, when a tagged field is nil, or when two
fields share a key. `Freeze` and `RestoreBundle` take a `provider → services` map:

```go
import (
    cloudemu "github.com/stackshy/cloudemu/v2"
    "github.com/stackshy/cloudemu/v2/persist"
)

aws := cloudemu.NewAWS()
services, err := aws.SnapshotServices()
if err != nil {
    return err
}

// Take the state and write it. Nothing may write to the providers during
// Freeze; WriteBundle can run next to new writes. The nil clock and the 0 mean
// that Freeze has no time limit.
frozen, err := persist.Freeze(ctx, map[string]persist.Services{"aws": services}, persist.Options{IncludeBodies: true}, nil, 0)
if err != nil {
    return err
}

out, err := os.Create("state.json")
if err != nil {
    return err
}
defer out.Close()

if err := frozen.WriteBundle(ctx, out); err != nil {
    return err
}

// Later, into a freshly built provider set:
fresh := cloudemu.NewAWS()
targets, err := fresh.SnapshotServices()
if err != nil {
    return err
}

in, err := os.Open("state.json")
if err != nil {
    return err
}
defer in.Close()

_, err = persist.RestoreBundle(ctx, in, map[string]persist.Services{"aws": targets}, nil)
return err
```

The key comes from the tag, not the field name, so renaming a field keeps older
snapshots restoring. AWS tags its global services (IAM, Route 53, CloudFront,
Global Accelerator, Savings Plans, STS and the ROSA cluster manager, OCM) `,global`; `cloudemu serve`
saves those once under `aws` and every region's other services under
`aws@<region>`.

`persist.Options{IncludeBodies: false}` (the default) gives a metadata-only
snapshot. To keep a state in memory, `Frozen.Capture` returns a `*persist.Capture`,
which `Apply` restores as often as you like; it shares the object bodies with the
running state, so it copies none. `ReadBundle` makes one from a bundle.
`VerifyBundle` checks a bundle and keeps nothing of it, and `ReadBundleMeta` reads
only its `meta`. A bundle that does not read fails with `ErrIncomplete`, `ErrDamaged`,
`ErrFormat` or `ErrOlderBuild` before anything is restored.

Restore into freshly built (empty) providers. `RestoreBundle` and `Apply` return a
`*persist.RestoreError` with every service that failed, an unknown service key or a provider without a target
included; throw the providers away then, because they hold a part of the snapshot.

## Bundle format

A bundle is one JSON object, without white space, whose members come in this order:

```json
{"format": "cloudemu-snapshot", "formatVersion": 6,
 "meta": {"name": "baseline", "createdAt": "2026-01-02T03:04:05Z", "cloudemuVersion": "...", "providers": ["aws", "gcp"]},
 "idCounter": 42,
 "providers": {"aws@us-east-1": {"s3": {"state": {}, "bodies": ["<sha256>"]}}},
 "bodies": {"<sha256>": "<base64>"},
 "end": {"segments": 1, "bodies": 1, "sha256": "..."}}
```

- `meta` is there only for a named snapshot.
- `idCounter` is the last number the ID generator gave out, so IDs made after a
  restore are new.
- `providers` has each service's `state`, and in `bodies` the digests of the object
  bodies the state names.
- The top-level `bodies` has the bytes, each distinct chunk once.
- `end` comes last. It counts the services and the bodies, and its `sha256` covers
  the ID counter, every state and every body digest. A bundle without `end` was cut
  short, and one that does not match its `end` was changed. Neither loads.

A bundle edited by hand does not match its `end`. To change a state, load it, change
it through the cloud's API, and save it again.

## Notes

- Object bodies (S3, Cloud Storage, Azure blobs, OCI objects, ECR layers,
  CodeArtifact assets, Lambda function and layer zips) are not in the state of their service.
  The state names each body by the SHA-256 of its chunks, and the top-level
  `bodies` map of the file holds every distinct chunk once, so the same content
  stored in ten objects, or in two clouds, takes the room of one. A restore checks
  every chunk against its name and fails when one is missing or damaged.
- With `--storage=localfs`, the state directory and a named snapshot say where the
  bytes of an object are instead of holding them, and the files stay on disk for as
  long as one of them needs them. Keep `--storage-dir` together with the state file. A
  bundle (`cloudemu snapshot save`, `GET /_cloudemu/snapshot`) carries the bytes, so it
  also loads into a server without the engine; to write it, serve reads them all into
  memory.
- A build reads one format and never converts an older one. A state file written
  by an older build (schema 5 or earlier) stops `serve --persist` at start:
  `state file <path>: written by an older build (schema 5); this build reads
  format 6; nothing was changed: ...`. Keep the file for the build that wrote it,
  or move it away and start empty. A file of a newer format stops start the same
  way, and an admin restore or `cloudemu snapshot load` of another format answers
  with the same error.
- A GCP project has to exist, also after a restore. A state file saved when any
  project id was accepted keeps its resources, but the projects it does not hold
  must be created or named with `--gcp-project` before their resources can be read.
- Seed fixtures ([`/_cloudemu/seed`](standalone-server.md#resetting-state-between-tests-_cloudemu)
  and the [`seed`](https://pkg.go.dev/github.com/stackshy/cloudemu/v2/seed)
  package) are the other option: they build a known baseline from a declarative
  file instead of restoring a captured state.
- Firestore keeps the time of its last commit, so a write after a restore always
  gets a later time than the restored ones. Open transactions are not saved: a
  commit that names one fails with `INVALID_ARGUMENT`, like that of an expired
  transaction.
