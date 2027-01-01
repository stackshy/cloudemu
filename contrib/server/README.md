# The server with real engines

`cloudemu-server` is `cloudemu serve` that can also run things. Create a Postgres database in RDS and you can query it. Upload a Lambda function and your code runs. With no extra flags it behaves exactly like `cloudemu serve`.

It is a Go module of its own, because Postgres, Redis and the Docker code are big dependencies that the normal `cloudemu` should not carry.

This page is about running and building it. [Real engines](../../docs/server.md#run-real-databases-functions-and-containers) explains what each engine does, how to connect to it and what happens on a restart.

## Run it with Docker

The image is `ghcr.io/stackshy/cloudemu:engines`. This one has a real Postgres and a real Redis:

```bash
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 127.0.0.1:5432:5432 -p 127.0.0.1:6379:6379 \
  -e CLOUDEMU_DB=postgres -e CLOUDEMU_CACHE=redis \
  ghcr.io/stackshy/cloudemu:engines
```

Every engine is off until you ask for it, so this is the plain in-memory server:

```bash
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 \
  ghcr.io/stackshy/cloudemu:engines
```

MySQL, containers and virtual machines run in Docker themselves. For those, hand your Docker socket to the container:

```bash
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -e CLOUDEMU_DB=mysql -e CLOUDEMU_CONTAINERS=docker \
  ghcr.io/stackshy/cloudemu:engines
```

> **Whoever has the Docker socket controls your machine.** Do this only on a computer you trust, never on a shared CI runner. The other engines don't need it.

For a fixed version, use a tag such as `:vX.Y.Z-engines`. Python and Node are in the image, so `--functions=subprocess` works without any setup.

## Run it from source

```bash
cd contrib/server
go run . --db=postgres --cache=redis
```

Postgres and Redis listen where `--host` says, so here only your machine can reach them. Some other combinations:

```bash
go run . --functions=subprocess                          # run Lambda code with your python3 or node
go run . --storage=localfs --storage-dir ./objects       # objects are files on your disk
go run . --all-real                                      # everything, needs Docker
```

Then use it like any other CloudEmu server: `eval "$(cloudemu env)"` points your shell at it.

## Choose the engines

You can use a flag or a variable. The flag wins.

- `--db` or `CLOUDEMU_DB`: `postgres`, `mysql` or `both`. MySQL needs Docker.
- `--cache` or `CLOUDEMU_CACHE`: `redis`
- `--functions` or `CLOUDEMU_FUNCTIONS`: `subprocess`
- `--containers` or `CLOUDEMU_CONTAINERS`: `docker`
- `--compute` or `CLOUDEMU_COMPUTE`: `docker`
- `--storage` or `CLOUDEMU_STORAGE`: `localfs`. The files go to `--storage-dir`, or to a temporary directory if you don't name one. With `--persist` you have to name one.

All the flags of `cloudemu serve` work as well, for ports, saving, seeds and access. They're in the [list of flags](../../docs/server.md). For `--enforce-auth`, see [Test your IAM policies](../../docs/features.md#test-your-iam-policies).

## Did my engine start?

The server tells you at the start:

```
engines:
  db          real (embedded postgres)
  cache       real (miniredis)
  functions   off
  compute     fell-back-to-memory (no docker socket)
  containers  off
  storage     real (localfs)
```

`fell-back-to-memory` means that the engine couldn't start and the server went on without it. There are two reasons. Either Docker doesn't answer, often because the socket isn't mounted. Or you run the server as root, and Postgres refuses that. With `--db=both` as root you still get MySQL. A warning on stderr says the same, also with `--quiet`.

## Users and files in the image

The server runs as the user `cloudemu` with the ID 10001, because Postgres doesn't want root. The container starts as root for a moment, gives that user access to the Docker socket and then switches. So you need no `--group-add`.

You can pick another user with `--user "$(id -u)"`. Postgres works with that too. But the switch is skipped, so for the Docker socket you add its group yourself: `--group-add "$(stat -c %g /var/run/docker.sock)"`.

The user has to be able to write to every file you name, such as `--state-file` and `--storage-dir`. The directory `/data` is there for that. Mount a volume on it with `-v cloudemu-data:/data` and add `--persist --state-file /data/state.json`.

If saving fails with `permission denied`, the volume probably comes from an old image that ran as root. Give it to the new user once:

```bash
docker run --rm -v cloudemu-data:/data --entrypoint chown ghcr.io/stackshy/cloudemu:engines -R 10001:10001 /data
```

For a directory of your own, run `sudo chown -R 10001:10001 <dir>`.

## Reset and stop

`POST /_cloudemu/reset` empties the engines and keeps them running. It drops the databases, stops the Redis servers and containers and removes the functions. The files of `--storage=localfs` stay.

When you stop the server, it finishes open requests, saves the state and then stops every engine and container it started.

## Build the image

Run this in the root of the repository, because the build needs the other modules too:

```bash
docker build -f contrib/server/Dockerfile -t cloudemu-server .
```
