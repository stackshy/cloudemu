# Real engines

By default nothing real runs: resources are in-memory API state. Real engines make selected resources do real work, while everything else stays in memory.

## From Docker or the CLI

The `ghcr.io/stackshy/cloudemu:engines` image (and the `cloudemu-server` binary in [contrib/server](../contrib/server)) accepts engine flags:

```bash
docker run --rm -p 4566-4570:4566-4570 ghcr.io/stackshy/cloudemu:engines \
  --host 0.0.0.0 --functions=subprocess --cache=redis
```

| Flag | Env | Effect | Needs Docker |
|---|---|---|---|
| `--functions=subprocess` | `CLOUDEMU_FUNCTIONS` | Lambda, Azure Functions and Cloud Functions run your Python or Node code | No |
| `--cache=redis` | `CLOUDEMU_CACHE` | Caches serve the Redis protocol | No |
| `--db=postgres\|mysql\|both` | `CLOUDEMU_DB` | Managed databases run on real Postgres or MySQL | MySQL only |
| `--compute=docker` | `CLOUDEMU_COMPUTE` | VMs run their boot scripts in containers | Yes |
| `--containers=docker` | `CLOUDEMU_CONTAINERS` | ECS, Azure Container Instances and Cloud Run run real containers | Yes |
| `--storage=localfs` | `CLOUDEMU_STORAGE` | Object storage keeps bytes on disk (`--storage-dir`); add `--persist` to keep buckets and objects across restarts | No |
| `--all-real` | | All of the above | Yes |

All engines default to `off`. The startup banner prints each engine as `real`, `off`, or `fell-back-to-memory` when a Docker-backed engine is selected but no Docker socket is available; the server still starts in that case. Mount the socket with `-v /var/run/docker.sock:/var/run/docker.sock` for Docker-backed engines. The image includes `python3` and `nodejs`.

`--storage=localfs` keeps each account's objects apart, so an S3 and a GCS bucket of the same name never share a file: `<storage-dir>/ns/<namespace>/buckets/<bucket>/`, where the namespace is `aws/s3/<account>`, `azure/blob/<subscription>/<account>`, `gcp/gcs/<project>` or `oci/objectstorage/<namespace>` with `/` written as `%2F`. Below it, every write of an object is a file of its own, `versions/<key>/<version>`, with a random version that is not the version id of the cloud. The file goes away once no object, version or saved state uses it; a crash, a reset or a rewind can leave files behind that nothing uses, which are safe to delete together with the state file. In these names each byte other than `a-z`, `0-9`, `-`, `_` and `.` is written as `%XX` (`Reports/q3.txt` is `%52eports%2Fq3.txt`), and a name longer than 255 bytes is `~` and the SHA-256 of the key, so keys such as `p/q` and `p//q`, or `X` and `x`, never share a file. A storage directory of an older build is not read; start with an empty one.

Known issue: `--db=postgres` fails inside the Docker image because Postgres refuses to initialize as root ([#1819](https://github.com/stackshy/cloudemu/issues/1819)).

## Restore and restart

A snapshot holds the resources, not the data inside an engine. After a restore, a rewind, `cloudemu snapshot load` or a start with `--persist`, serve starts what the state needs:

- Databases and caches run again and are empty. The master user, its password and the database name are the ones they had. The snapshot holds the password, so keep the file private.
- Functions get their stored code. A snapshot without object bytes (`--persist-metadata-only`) has no code; invoking such a function fails until you deploy it again.
- VMs boot again with their boot script. Running ECS tasks and Azure container groups with restart policy `Always` start again. Containers that ran to completion, Cloud Run jobs included, do not.

The host and port of a resource can change, so read them again. A resource that does not start stays in the state, and the answer names it under `warnings`.

## From Go

Wire engines in with `config.With<X>Engine(...)`:

- [contrib/realengine](../contrib/realengine): no Docker. Embedded Postgres, miniredis, and `python3` / `node` for function code.
- [contrib/dockerengine](../contrib/dockerengine): MySQL, VM boot scripts, ECS / ACI / Cloud Run containers and the Azure Functions host.

You own the engines you pass in: `Provider.Close()` never closes them, so close each one yourself when you are done.
Under `serve` the server owns them. `POST /_cloudemu/reset` empties them (drops the provisioned databases, stops the
caches and containers, removes deployed functions) and keeps them running; shutdown closes them once, after the final save.
After `persist.Apply` or a mock's `Restore`, call `ReconcileEngines(ctx)` (`config.EngineReconciler`) on the services that
have it to start their resources.
