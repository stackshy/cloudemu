# Real engines without Docker

With these packages, CloudEmu in your Go program runs a real Postgres, a real Redis and your real function code. You create a database through the AWS SDK as always, and then you can query it. Nothing here needs Docker.

This is a Go module of its own, so your project gets these dependencies only if you use them. MySQL, containers and virtual machines are in [contrib/dockerengine](../dockerengine). If you don't write Go, use [the server](../server) that has all of them.

## Use it

```bash
go get github.com/stackshy/cloudemu/contrib/realengine
```

Make the engines and pass them to the cloud. Run `go mod tidy` once your code has the imports:

```go
import (
    cloudemu "github.com/stackshy/cloudemu/v2"
    "github.com/stackshy/cloudemu/v2/config"
    "github.com/stackshy/cloudemu/contrib/realengine/functions"
    "github.com/stackshy/cloudemu/contrib/realengine/postgres"
    "github.com/stackshy/cloudemu/contrib/realengine/redis"
)

db := postgres.New(0)
rd := redis.New()
fn := functions.New()
defer db.Close()
defer rd.Close()
defer fn.Close()

cloud := cloudemu.NewAWS(
    config.WithDatabaseEngine(db),
    config.WithCacheEngine(rd),
    config.WithFunctionEngine(fn),
)
```

Create an RDS Postgres instance or an ElastiCache Redis, ask for its endpoint and connect with any client. When you delete it, the database or the Redis is gone too. Everything without an engine works as before.

## Postgres

It stands behind RDS and Aurora on AWS, PostgreSQL Flexible Server on Azure, and Cloud SQL and AlloyDB on GCP. The first start downloads a Postgres binary with [embedded-postgres](https://github.com/fergusstrange/embedded-postgres).

`postgres.New(0)` listens on 5432. Azure and GCP never tell a client the port, so clients expect that one. Only one server can have it. On AWS the endpoint contains the port, so any port works.

`New` listens on `127.0.0.1` only. `postgres.NewOn("0.0.0.0", 0)` also takes connections from other machines and from outside a container.

All your instances live in one Postgres server. Each is a database, and each master user is a role. If two instances use the same user name, they share the role, and the password of the newer one counts. This matters most on Cloud SQL, where the user is always `postgres`.

The master user can create the usual extensions, such as `pg_stat_statements` and `pgcrypto`. `dblink`, `postgres_fdw`, publications `FOR ALL TABLES` and `session_replication_role` are refused, because they reach other hosts or skip checks.

## Redis

It stands behind ElastiCache, Azure Cache for Redis and Memorystore, and it is [miniredis](https://github.com/alicebob/miniredis). `redis.New()` gives each cache a random port on `127.0.0.1`. `redis.NewOn("0.0.0.0")` listens everywhere and hands out the ports from 6379 upwards. It speaks no TLS, so turn TLS off in your client. On Azure, `sslPort` leads to the same plain port.

## Functions

Your `python3` or `node` runs the code you upload to Lambda. If the handler raises an error, you get `X-Amz-Function-Error`, as on AWS. Cloud Functions works too, but with Python only when it is called over HTTP.

Upload a `.zip` with the handler file at its top level, and name the handler `file.function`, for example `index.handler`. Handlers in nested packages aren't found. Functions from a container image don't run and answer as they do without an engine.

## Tests

Run `go test ./...` in this directory. The tests create resources with the AWS SDK and then use them with real clients. The function tests need `python3` and `node`, and fail without them.
