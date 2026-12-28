# Saving your state

CloudEmu keeps everything in memory, so a restart gives you an empty cloud. If you'd rather keep your buckets, tables and queues, start it with `--persist`:

```sh
cloudemu start --persist
aws --endpoint-url http://localhost:4566 s3 mb s3://photos

cloudemu stop
cloudemu start --persist

aws --endpoint-url http://localhost:4566 s3 ls     # photos is still there
```

```
   cloudemu start --persist
            |
            |   every 15 seconds, and when you stop it
            v
   ~/.cloudemu/snapshot.json   and   snapshot.json.d/
            |
            |   next start
            v
   the same resources with the same IDs
```

This works for every service in every cloud, and for what you create inside Kubernetes clusters. An EC2 instance comes back with the ID it had, and an access key you got before the restart still signs requests after it.

> **A saved state contains your secrets.** Passwords, secret values, access keys and private keys are all in there, unencrypted. Don't commit one, and think before you send one to somebody.

To throw the state away, run `cloudemu delete`.

<a id="--persist-always-on-durability"></a>

## In the foreground or in Docker

`cloudemu start` picks the place for the files. `cloudemu serve` wants to hear it from you:

```sh
cloudemu serve --persist --state-file ./state.json
```

With Docker, put the file in a named volume:

```sh
docker run -p 4566:4566 -v cloudemu-data:/data ghcr.io/stackshy/cloudemu:latest \
  serve --host 0.0.0.0 --persist --state-file /data/state.json
```

You can remove the container and start a new one on the same volume, and your resources are back.

A directory of your own machine works too, but the container runs as user 65532 and can't write there by default. Create the directory first, then add `-v "$PWD/state:/data"` and `--user "$(id -u):$(id -g)"` to the command.

If you also use `--storage=localfs`, keep its `--storage-dir` together with the state file. The state only says where the bytes of an object are. A file from `cloudemu snapshot save` has the bytes in it and loads anywhere.

Always mount the directory and never the state file alone. Docker doesn't let CloudEmu replace a file that is a mount, so it refuses to start on one.

## Save points

`--persist` keeps one state, the latest. Sometimes you want several, for example a prepared database that each test run starts from. Save it under a name and load it whenever you like, without a restart:

```sh
cloudemu snapshot save baseline
# run something destructive
cloudemu snapshot load baseline

cloudemu snapshot list
cloudemu snapshot delete baseline
```

`load` replaces everything, so whatever you created since the save is gone. `save` won't overwrite a name unless you add `--force`.

Each save point is one file, `~/.cloudemu/snapshots/<name>.json`. Copy it to a colleague's machine and they can load it as well. `cloudemu delete` leaves these files alone.

These commands work with a server that you started with `cloudemu start`. For `serve` and Docker, use HTTP.

<a id="admin-endpoint-_cloudemusnapshot"></a>

## Over HTTP

Download the whole state, and put it back later:

```sh
curl http://localhost:4566/_cloudemu/snapshot > backup.json
curl -X POST http://localhost:4566/_cloudemu/snapshot -T backup.json
```

It doesn't matter which cloud's port you call. You always get everything.

You can also keep save points inside the server. They are quick, which is nice between tests. A reset keeps them, but they are gone when the server stops:

```sh
curl -X POST   http://localhost:4566/_cloudemu/snapshot/baseline            # save
curl -X POST   http://localhost:4566/_cloudemu/snapshot/baseline/rewind     # go back to it
curl -X POST   http://localhost:4566/_cloudemu/snapshot/baseline/fork/try2  # copy it to a new name
curl           http://localhost:4566/_cloudemu/snapshot/                    # list
curl -X DELETE http://localhost:4566/_cloudemu/snapshot/try2                # delete
```

With `--enforce-auth` all of these need the admin token: `-H "Authorization: Bearer $CLOUDEMU_ADMIN_TOKEN"`. With `--admin=false` they are switched off.

If you'd rather describe your starting point in a file than record it, look at [seeding](standalone-server.md).

## When does it save?

Every 15 seconds if something changed, and once more when you stop it. So after a crash or a `kill -9` you lose 15 seconds of work at most. If that doesn't suit you, choose another `--persist-strategy`:

- `on-request` saves right after a change. While changes keep coming it still saves at least once a second, so a crash costs you about a second.
- `on-shutdown` saves when you stop the server. A crash costs you everything since the start.
- `manual` never saves by itself. You keep what is in your last snapshot.

The default is called `scheduled`. To have it save more or less often, set `--persist-interval`.

`CLOUDEMU_PERSIST_STRATEGY` and `CLOUDEMU_PERSIST_INTERVAL` do the same. The names will look familiar if you know LocalStack.

Your requests don't wait for the disk. CloudEmu holds new ones back only for the moment it needs to take a picture of the state, and writes the files afterwards.

If your objects are large and you don't need their contents, add `--persist-metadata-only`. After a restart, objects whose contents were never saved are still listed but have size 0. The same goes for Databricks files and notebooks.

## What doesn't come back

- Open streams and watches. `kubectl` and most clients reconnect on their own.
- Firestore transactions that were still open.
- A Cognito sign-in that was waiting for a challenge. The user signs in again.
- Messages and webhooks that were on their way.
- Most client tokens, so a retry after the restart can create a second resource.
- With `--async-settle`, states like "creating". A restored resource is ready.
- What a [real engine](real-engines.md#restore-and-restart) holds, such as the rows of a real Postgres or the keys of a real Redis.

## When something goes wrong

**CloudEmu refuses to start.** It can't read the state file, and it won't overwrite a file it can't read. Maybe the file is damaged, another server is using it, or it comes from a different version. The message names the file and says what to do.

**The file is from an older version.** CloudEmu reads one format and doesn't convert older ones:

```text
cloudemu: restore persisted state: state file ./state.json: written by an older build (schema 5); this build reads format 6; nothing was changed: move or delete it and ./state.json.d to start empty
```

Go back to the version that wrote it, or start empty.

**A save fails**, for example because the disk is full. CloudEmu logs the error and tries again. Until a save works, `/_cloudemu/health` answers 503 and tells you why.

**A snapshot doesn't load.** A load works completely or changes nothing. The answer lists every part that didn't fit.

---

The rest of this page is for looking things up.

## State directory

With `--persist` the state is a small file and a directory next to it:

```text
state.json                                          names the files below
state.json.d/segments/aws@us-east-1/s3.<hash>.json  one file per service
state.json.d/bodies/sha256/ab/ab12...               contents of objects
state.json.d/LOCK                                   held by the running server
```

The two belong together, so move, copy and delete them together.

A save writes only the services that changed. The new files are written first and `state.json` is replaced last, so a power cut in the middle leaves you with the save before.

Only one server can use a state at a time. (On a file system without locks CloudEmu can't check that. It warns and starts.) If something else changes or deletes `state.json` while the server runs, saves fail until the file is back.

If you start with fewer clouds, say `--providers aws`, the saved state of the others stays on disk until you run them again.

This file isn't a snapshot, and the two can't be swapped. To turn a state into a single file, use `cloudemu snapshot save` or `GET /_cloudemu/snapshot`.

## What happens on stop

Ctrl-C, `cloudemu stop` and `docker stop` all do the same:

1. New connections are refused. Calls that only wait, such as an SQS long poll or a Kubernetes watch, end at once. An upload that sends nothing for 2 seconds fails.
2. Other running requests get time to finish: 6 seconds with `--persist`, 10 without. After that they are cut off and CloudEmu exits with an error code.
3. The state is saved, even if requests were cut off.

Both times come from `--shutdown-timeout` (10 seconds). With `--persist`, 4 seconds of it are kept for the save, but never more than half. If your state is so big that saving takes longer, Docker may kill the container too early. Give it more time with `docker stop -t 60` or `stop_grace_period: 60s` in Compose.

If the last save fails, CloudEmu exits with an error code as well.

## Busy moments

A snapshot shows one moment, so CloudEmu lets running requests finish before it takes one. Uploads, long polls, streams and `kubectl exec` don't count as running while they only wait.

If a request keeps the state busy for more than a second, a background save is skipped and tried again. `skippedSaves` in `/_cloudemu/health` counts these. If nothing could be saved for three intervals and at least 30 seconds, health answers 503.

A snapshot over HTTP answers 503 with `Retry-After: 1` in that case, and `cloudemu snapshot save` tries again by itself. A load, a rewind and a reset wait up to 5 seconds before they do the same.

## Restore policy

A load builds a new, empty cloud next to the running one, fills it and swaps the two at the end. If any part fails, the running state stays as it was, and you get a 400 with all the reasons:

```json
{"error": "aws@us-east-1/sqs: ...", "failures": ["aws@us-east-1/sqs: ..."]}
```

A load fails when

- the file was cut short, edited or written by another version
- it has a service that this version doesn't know
- something it needs is missing, such as the resource group of an Azure resource or the Kubernetes side of an EKS cluster
- it has resources of a cloud that isn't running, such as GCP resources for a server with `--providers aws`

A cloud or service that is missing in the snapshot starts empty.

One small catch: for a cloud that isn't running, CloudEmu only counts resources. If all you did there was change a resource that exists from the start, like a tag on the default VPC, the load works and that change is lost.

After the swap CloudEmu empties its real engines and starts the ones the new state needs. If that fails, the load still counts, and the problem is listed under `warnings` in the answer.

## Long-running operations

If your app was polling an operation in Azure, GCP or OCI, it can go on after a restart. Old operations are dropped when there are too many: Azure keeps the newest 50,000, GCP 1,000 per parent (such as a location in a project) and OCI 1,000 per compartment.

## GCP projects

A project must exist before you can use what is in it, also after a load. If a snapshot has resources in a project that it doesn't know, create the project or start with `--gcp-project <id>`.

## Kubernetes

The clusters keep their addresses, certificates and tokens, so a kubeconfig from before the restart keeps working. Everything inside comes back too, custom resources included. Only a reset makes a new certificate authority, and then you need a new kubeconfig.

## From Go

The `persist` package does the same for Go code. This saves an AWS provider to a file and loads it into a new one:

```go
aws := cloudemu.NewAWS()

services, err := aws.SnapshotServices()
if err != nil {
    return err
}

// Don't write to the provider while Freeze runs. The nil and the 0 mean no time limit.
frozen, err := persist.Freeze(ctx, map[string]persist.Services{"aws": services},
    persist.Options{IncludeBodies: true}, nil, 0)
if err != nil {
    return err
}

var file bytes.Buffer // or an *os.File
if err := frozen.WriteBundle(ctx, &file); err != nil {
    return err
}

fresh := cloudemu.NewAWS()

targets, err := fresh.SnapshotServices()
if err != nil {
    return err
}

_, err = persist.RestoreBundle(ctx, &file, map[string]persist.Services{"aws": targets}, nil)
return err
```

Without `IncludeBodies` the contents of objects are left out.

Always load into a provider you just created. If `RestoreBundle` fails, throw that provider away, because it may hold half of the snapshot. The error is a `*persist.RestoreError` that lists every service that failed. A file that can't be read at all gives `ErrIncomplete`, `ErrDamaged`, `ErrFormat` or `ErrOlderBuild`.

If you want to go back to the same state many times, keep it in memory: `frozen.Capture` gives you a `*persist.Capture`, and `persist.Apply` loads it as often as you like. `VerifyBundle` checks a file without loading it, and `ReadBundleMeta` reads only its name and date.

## Bundle format

A snapshot file is one JSON object on one long line:

```json
{"format": "cloudemu-snapshot", "formatVersion": 6,
 "meta": {"name": "baseline", "createdAt": "2026-01-02T03:04:05Z", "cloudemuVersion": "...", "providers": ["aws", "gcp"]},
 "idCounter": 42,
 "providers": {"aws@us-east-1": {"s3": {"state": {}, "bodies": ["<sha256>"]}}},
 "bodies": {"<sha256>": "<base64>"},
 "end": {"segments": 1, "bodies": 1, "sha256": "..."}}
```

`meta` is only there if the snapshot has a name. `providers` holds the state of each service, with one entry per AWS region and one, `aws`, for the global services such as IAM. The contents of objects are in `bodies`, each piece once, however many objects share it. `idCounter` makes sure that new IDs stay new.

`end` has a checksum over the rest. You can run the file through `jq .` to read it, and that copy still loads. If you change a value, it no longer does. To change a state, load it, change it with the normal cloud API and save it again.
