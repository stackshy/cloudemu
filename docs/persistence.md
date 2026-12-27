# Persistence (snapshot & restore)

CloudEmu keeps all state in memory. By default, everything you create is lost
when the process exits, and `/_cloudemu/reset` empties it. Persistence is opt-in:
CloudEmu doesn't write to disk unless you ask it to. When you do, it saves the
whole emulator and can restore it into a fresh instance.

Two things to know about it:

- It covers every stateful service (any service that holds in-memory state) in
  AWS, Azure, GCP and OCI. A completeness test (`persist/completeness_test.go`)
  fails the build if someone adds a stateful service without persistence support.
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
  nothing changed, it writes nothing, so reads leave the disk alone. Many
  services count their writes. A save does not encode one whose count stands
  still, so a large one that nobody uses costs nothing. Without bodies
  (`--persist-metadata-only`) every service is encoded.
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

Details:

- Saves run on a background goroutine, never in the request path. So `on-request`
  (unlike LocalStack's `ON_REQUEST`) never blocks a client call.
- Only one save runs at a time. Triggers that arrive during a save are merged and
  checked again when it finishes, so saves slower than the interval don't pile up.
- Every request runs in a write scope: HTTP requests on every listener (the
  Kubernetes port included), gRPC calls (Bigtable admin), seeds and background
  ticks. When a scope ends under `--persist`, the next save is due, so a write
  that only reaches the gRPC listener is saved like an HTTP write. Reads count
  too, because some APIs change state on a GET. A tick counts only when it
  changed something.
- A scope parks while it waits: while it reads the request body, after its
  first 64 KiB of response or its first flush, and during long waits such as an
  SQS long poll, a Kinesis or Logs live stream, a Step Functions sync wait, a
  Kubernetes watch or exec, or a chaos delay.
- Every snapshot is one instant across all clouds and the Kubernetes data plane.
  To take one, serve lets the running writes finish (for up to 1 s), holds new
  ones back while it takes a view of the state, and lets them go on before it
  encodes the view and writes the files. A snapshot never holds a child whose
  parent it lacks because of a write that was half done.
- A save that cannot pause the writers within 1 s is skipped, so no half-done
  write reaches the disk. The next save tries again. `/_cloudemu/health`
  counts these saves in `skippedSaves`. On shutdown, the final save tries again
  until `--shutdown-timeout`.
- Every save (background, on-request and shutdown) includes object bodies by
  default, so an S3 object survives a crash with its contents instead of coming
  back as an empty key. LocalStack behaves the same way. Pass
  `--persist-metadata-only` to write no new bodies, for a smaller and faster save;
  objects without a saved body come back empty until re-uploaded.

### What a snapshot keeps

All durable state lives in the providers, and every provider service with state
is in the snapshot, under a name of its own. That covers what is not a resource
of the control plane too:

- data: objects and their versions, table rows and items, queue messages with
  their receive counts and locks, log events, metric series and alarm states,
  secrets and keys with their versions;
- uploads in progress: S3, Cloud Storage, Blob Storage and OCI multipart and
  resumable uploads, ECR layers and Cloud Functions sources;
- sign-in: IAM keys, STS sessions, service account keys, OAuth tokens and the CA
  of the clusters, so credentials handed out before a restart work after it;
- counters, deduplication windows of queues and expiry times, so no id is given
  out twice and a TTL ends when it would have;
- long-running operations and the deployments of Azure Resource Manager.

It leaves out what belongs to the running process: open streams, watches and
sessions of Live Tail, open Firestore transactions, compiled templates and other
caches, deliveries in flight, the retry windows of most client tokens, settle
windows (a restored resource reports its settled state), and what a real engine keeps (database rows, cache keys, files
and logs of containers and VMs). `TestGuardSnapshotCoverage` fails for a state
field that is not saved and has no line in
`internal/archguard/testdata/snapshot_coverage.txt` that says why.

### Long-running operations

A snapshot keeps the OCI work requests and the operations of the GCP services.
A client that started one before a restart can still poll it afterwards, and list
it where the API has a list. The provider keeps the newest 1,000 operations of
each parent of a GCP service, such as a project's location.

### A state file serve cannot read or write

serve never replaces a state it cannot read. If the state file is not valid JSON,
is cut short, has another format version, is a directory or cannot be opened, or if
a file in the state directory is missing or has other bytes than were saved,
`serve --persist` (and `cloudemu start --persist`) stops at start with an error
that names the file and leaves everything as it is:

```text
cloudemu: restore persisted state: state file ./state.json: the state file is missing or empty, but /work/state.json.d holds saved data; nothing was changed: move or delete it and ./state.json.d to start empty
```

Move or delete both to start empty. Without a state directory, a missing state
file or an empty one is a first run and starts empty.

A save that fails (a read-only or full disk, a missing directory) logs
`error: save state file <path>: <err>` every time it fails, and
`/_cloudemu/health` answers 503 until a save succeeds:

```json
{"status": "unhealthy", "stateFile": "./state.json", "error": "..."}
```

The state stays marked as changed, so the next save tries again. If the save on
shutdown fails, serve exits non-zero.

Skipped saves (see above) are no failure at first. When changed state stays
unsaved because of them for three save intervals, and for 30 s at least, serve
logs the error once and health answers the same 503 until a save succeeds.

### Crash-safe writes

Each save is atomic. Every file is written to a temp file, `fsync`ed and `rename`d
into place. The manifest comes last, once the directories of the new files are
`fsync`ed, and then its own directory is. A crash or power loss at any point leaves
the state of the save before (or none), never half of one. What the crash left
behind is removed at the next start. On macOS a
save flushes the cache of the drive once, before the manifest is replaced.

### Kubernetes data-plane

The shared Kubernetes data plane is persisted too, as the service `dataplane` of
the provider `kubernetes`, next to the clouds under `providers`. The service `pki`
holds the CA the clusters advertise and its private key, so a kubeconfig works
after a restart or a restore. A reset makes a new CA. Everything a client created
through an EKS/AKS/GKE cluster's kubeconfig endpoint survives a stop/start and a
crash: Namespaces, Pods, Deployments, Services and their Endpoints,
ConfigMaps/Secrets, every registry-backed kind (ReplicaSets, Jobs, Ingresses, …),
and CustomResourceDefinitions with their custom resources. State is keyed by the
cluster UID that the kubeconfig embeds. After a restart, `DescribeCluster` returns
the same `…/k8s/<uid>` endpoint and it still serves the pods and deployments it had
before, so a kubeconfig saved before the restart keeps working unchanged. The
cluster-wide `resourceVersion` and the Service ClusterIP / Pod IP allocators are
restored as well, so a `kubectl` create after the restore continues from the
restored state instead of colliding with it.

Limitation: watches don't resume. A restart drops the TLS connection, so a
`kubectl` or informer watch that was open before the crash reconnects and relists
(client-go's normal behavior on a dropped watch) instead of resuming from its last
`resourceVersion`. The data plane keeps no watch-event history across restarts. The
relist returns the restored state correctly; only the in-flight event stream is
lost.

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
  from a state file skips the sections of providers that are not running.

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
fields share a key. `Freeze` and `RestoreBundle` take a `provider → services` map
(`persist/example_test.go` runs this flow):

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
- The golden state `cmd/cloudemu/testdata/state_golden.json` holds every state
  row's resources in format 6, and `TestGoldenStateRestores` restores it on every
  run, with its times moved from `meta.createdAt` to now so nothing in it has
  expired. A change to the layout runs the golden tool (in
  `cmd/cloudemu/golden_state_test.go`); removing or retyping a key path needs a
  `FormatVersion` bump (`TestGuardFormatBump`).
- Seed fixtures ([`/_cloudemu/seed`](standalone-server.md#resetting-state-between-tests-_cloudemu)
  and the [`seed`](https://pkg.go.dev/github.com/stackshy/cloudemu/v2/seed)
  package) are the other option: they build a known baseline from a declarative
  file instead of restoring a captured state.
- Firestore keeps the time of its last commit, so a write after a restore always
  gets a later time than the restored ones. Open transactions are not saved: a
  commit that names one fails with `INVALID_ARGUMENT`, like that of an expired
  transaction.
