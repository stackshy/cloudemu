# Real engines

Normally CloudEmu only pretends to run things. You can create a Postgres database, but nothing answers on its port. With a real engine, something does: you get a Postgres you can query, a Redis you can write to and Lambda functions that run your code.

```sh
docker run --rm -p 4566-4570:4566-4570 ghcr.io/stackshy/cloudemu:engines \
  --host 0.0.0.0 --functions=subprocess --cache=redis
```

Upload a Python or Node function to Lambda and invoke it. The answer comes from your code.

## Pick your engines

All of them are off until you ask. These three run on their own:

- `--functions=subprocess` runs the code of Lambda, Azure Functions and Cloud Functions, in Python or Node.
- `--cache=redis` puts a Redis behind your caches.
- `--db=postgres` puts a Postgres behind your databases.

These need Docker:

- `--db=mysql` gives you MySQL, and `--db=both` gives you Postgres and MySQL.
- `--containers=docker` runs the containers of ECS, Azure Container Instances and Cloud Run.
- `--compute=docker` runs the boot script of each virtual machine in a container.

With `--storage=localfs`, the objects in your buckets are files on your disk, in `--storage-dir`. And `--all-real` turns on everything, with Postgres as the database.

Each one also has a variable: `CLOUDEMU_FUNCTIONS`, `CLOUDEMU_CACHE`, `CLOUDEMU_DB`, `CLOUDEMU_CONTAINERS`, `CLOUDEMU_COMPUTE` and `CLOUDEMU_STORAGE`. All flags of [`cloudemu serve`](standalone-server-reference.md) work here too.

For the engines that need Docker, give the container your Docker socket:

```sh
docker run --rm -p 4566-4570:4566-4570 -v /var/run/docker.sock:/var/run/docker.sock \
  -e CLOUDEMU_DB=mysql -e CLOUDEMU_CONTAINERS=docker ghcr.io/stackshy/cloudemu:engines
```

At the start the server prints what you got: `real`, `off` or `fell-back-to-memory`. The last one means there was no Docker, and the server went on without it.

## Connect to a database or cache

Create the database as usual, ask for its endpoint and connect with the user and password you chose. The address is `127.0.0.1`. With the Docker image, publish the ports of the engines too, under the same number:

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 127.0.0.1:5432:5432 -p 127.0.0.1:6379:6379 \
  -e CLOUDEMU_DB=postgres -e CLOUDEMU_CACHE=redis \
  ghcr.io/stackshy/cloudemu:engines
```

The first cache gets port 6379, the next one 6380 and so on. For three caches, publish `-p 127.0.0.1:6379-6381:6379-6381`. Another container in the same Docker network uses the name of the CloudEmu container instead of `127.0.0.1`.

You can also run the server on your machine, from source:

```sh
git clone https://github.com/stackshy/cloudemu && cd cloudemu/contrib/server
go run . --db=postgres --cache=redis
```

Then only your machine can connect, and each cache has a random port. With `--host 0.0.0.0` the databases are open to your network as well, as in the image.

A cache without an AUTH token or password lets everyone in who reaches its port, so keep the `127.0.0.1:` in front of the ports unless others should get in. A database without a password can only be used from the machine it runs on, which is the container if you use the image. The user you choose owns the database but is no Postgres superuser, as on RDS. A cache takes one AUTH token at a time: when you change it, the old one stops working at once.

Postgres listens on port 5432, so stop your own if it runs there. Don't run the server as root, because Postgres refuses to start then. Redis speaks no TLS.

## Restore and restart

[Saved states](persistence.md) and snapshots hold your resources, but not what is inside an engine. After a restart you have the same database with the same user and password, and it's empty.

- Caches are empty too.
- Functions have their code again, unless you saved with `--persist-metadata-only`. Then you have to deploy them again.
- Virtual machines run their boot script again.
- ECS tasks that were running start again, and so do Azure container groups with the restart policy `Always`. Containers that had finished stay finished.

An address can change, so ask for the endpoint again. If something doesn't start, it stays in the state and you find it under `warnings` in the answer to the restore.

The password of a database is in the saved file. Keep that file private.

## From Go

The engines are separate modules, so your project only gets the ones it uses. [contrib/realengine](../contrib/realengine) has those that work without Docker, and [contrib/dockerengine](../contrib/dockerengine) the others.

```go
db := postgres.New(0) // 0 means port 5432
defer db.Close()

cloud := cloudemu.NewAWS(config.WithDatabaseEngine(db))
```

Close each engine yourself. `cloud.Close()` leaves it running.

If you load a saved state from Go, call `ReconcileEngines(ctx)` on the services that have it. That starts the databases and containers in the state.

## Files on disk

With `--storage=localfs`, every write of an object is a new file:

```
<storage-dir>/ns/<account>/buckets/<bucket>/versions/<key>/<version>
```

`<account>` is `aws/s3/<account>`, `azure/blob/<subscription>/<account>`, `gcp/gcs/<project>` or `oci/objectstorage/<namespace>`, written as one name. Every character except `a-z`, `0-9`, `-`, `_` and `.` becomes `%XX`, so `Reports/q3.txt` is the file `%52eports%2Fq3.txt`. A key that gets longer than 255 bytes becomes `~` and its SHA-256.

`<version>` is random and has nothing to do with the version ID you see in the cloud. Because no file is ever written twice, a saved state still finds the bytes it had when you saved it. The file goes away when no object and no saved state needs it. After a crash, a reset or a rewind, a few files can stay behind.

Add `--persist` to find the buckets again after a restart. A storage directory from an older version is not read, so start with an empty one.
