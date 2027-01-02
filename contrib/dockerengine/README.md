# Real engines in Docker

With these packages, CloudEmu in your Go program starts Docker containers for what you create. An RDS MySQL instance is a MySQL you can query, an ECS task runs its image, and an EC2 instance runs its boot script.

You need a running Docker. What works without it, such as Postgres and Redis, is in [contrib/realengine](../realengine). If you don't write Go, use [the server](../server) that has all of them.

## Use it

```bash
go get github.com/stackshy/cloudemu/contrib/dockerengine
```

Run `go mod tidy` once your code has the imports:

```go
import (
    cloudemu "github.com/stackshy/cloudemu/v2"
    "github.com/stackshy/cloudemu/v2/config"
    "github.com/stackshy/cloudemu/contrib/dockerengine/mysql"
)

db := mysql.New(0)
defer db.Close()

cloud := cloudemu.NewAWS(config.WithDatabaseEngine(db))
```

The others work the same way. Pass `container.New()` to `config.WithContainerEngine`, `compute.New()` to `config.WithComputeEngine` and `azurefunctions.New()` to `config.WithFunctionEngine`.

## MySQL

`mysql.New` runs one `mysql:8.0` container behind RDS, Cloud SQL and Azure MySQL Flexible Server. Each instance gets a database in it and a user of its own. To have Postgres as well, combine the two with `dbengine.NewMultiEngine`.

`mysql.New(0)` listens on 3306. Azure and GCP never tell a client the port, so clients expect that one. On AWS any port works. The container speaks no TLS.

Give each instance its own master user name. If two share a name, only the newer instance can be reached with it. The older one loses its access. The name `root` is refused, as in the cloud.

## Containers

`container.New` runs ECS tasks, Azure Container Instances and Cloud Run jobs. You get the real exit code, state and logs through the SDK.

A task that should end, such as an ECS `RunTask`, a Cloud Run job or a container group with the restart policy `Never`, keeps the call waiting until it's done. Everything else runs in the background.

## Virtual machines

`compute.New` runs the user data of an EC2 instance in a container, and `GetConsoleOutput` returns what it printed. Every image ID gives you the same base image, `alpine:3.20` unless you choose another.

## Azure Functions

`azurefunctions.New` runs your app in Microsoft's own Python host image. Deploy it with `zipdeploy` and invoke it.

The app needs a function with the same name as the Function App, because CloudEmu calls `POST /api/<name>`. CloudEmu also has to know where your code starts, and Azure has no field for that. Set it as an app setting, for example `_CLOUDEMU_HANDLER=function_app.main`. Your code doesn't get to see this setting.

The container gets the app settings when the code is deployed, so deploy again after you change them.

The image exists only for amd64. On Apple Silicon it runs in emulation. `WithFunctionsPlatform` changes the platform.

## Tests

Run `go test ./...` in this directory. The tests start real containers, so they need Docker and fail without it.
