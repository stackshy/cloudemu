# Structure and naming

Where does a new file go, and what do you call it? This page tells you. If you wonder how the parts work together, read [architecture.md](architecture.md) instead.

Take S3 as the example. Its code is in three places:

```
services/storage/driver/    the interface that every cloud implements
providers/aws/s3/           the state and the rules of S3
server/aws/s3/              the HTTP side of S3
```

Once you know this pattern you can find any service. The rest of the page is the exact rules. Tests check most of them, so you'll hear about it if you miss one.

## 1. Folders

`<cloud>` is `aws`, `azure`, `gcp`, `oci` or `openshift`.

- **`services/<capability>/`** has a `driver/` package with the interface.
- **`providers/`** has the clouds, `kubernetes` and `operations`.
- **`server/`** has the clouds, `kubernetes`, and the shared packages `admin`, `authctx`, `grpc`, `serveflags`, `serverkit` and `wire`.
- **`contrib/`** has separate Go modules, for things with big dependencies.

`providers/kubernetes` is the Kubernetes engine behind the clusters of every cloud, and `server/kubernetes` is its HTTP side. `providers/operations` keeps the records of long-running operations for all clouds. The way each cloud writes them is in `server/wire/{azurearm,gcprest,ocirest}/operation.go`. `services/kubernetescluster` has only a driver: the types that EKS, AKS, GKE and the server share about a cluster.

The top level is fixed: `cmd`, `compat`, `config`, `contrib`, `docs`, `errors`, `examples`, `features`, `internal`, `persist`, `providers`, `seed`, `server` and `services`. Put new code, tests included, into one of these.

A real engine, such as a Postgres that runs behind RDS, goes to `contrib/realengine` if it works without Docker, and to `contrib/dockerengine` if it needs it. It implements an interface from `config/engine.go`. `contrib/server` builds the `cloudemu-server` binary that has them all.

## 2. Names of services

### 2.1 In `services/`: what it does

Use a general word that fits every cloud: `storage`, `compute`, `networking`, `database`, `serverless`, `messagequeue`.

If only one cloud has the thing, use the name of the product: `bedrock`, `vertexai`, `databricks`, `ecs`. That's why `services/azureai` and `services/azuresearch` have `azure` in their name. It belongs to the product.

### 2.2 In `providers/` and `server/`: what that cloud calls it

Use the short name people know, in small letters:

- **AWS**: `s3`, `ec2`, `vpc`, `iam`, `elbv2`, `dynamodb`, `route53`, `elasticache`, `cloudwatch`
- **Azure**: `blobstorage`, `virtualmachines`, `vnet`, `iam`, `loadbalancer`, `cosmosdb`, `dns`, `cache`, `monitor`
- **GCP**: `gcs`, `compute`, `vpc`, `iam`, `loadbalancer`, `firestore`, `clouddns`, `memorystore`, `monitoring`

Don't repeat the cloud. The folder above already says it, so it's `providers/azure/cache` and not `providers/azure/azurecache`.

Use the same name in `providers/<cloud>` and `server/<cloud>`. There is one exception: `providers/aws/vpc` is served by `server/aws/ec2`, because VPC calls are part of the EC2 API.

## 3. Names of files

Use `snake_case` and whole words: `nat_gateway.go`, not `natgw.go`.

A feature has the same file name in every layer. So `elastic_ip.go` in the provider and `elastic_ip.go` in the server are about the same thing, and one search finds both.

Some names are in use already: `nat_gateway.go`, `internet_gateway.go`, `network_interface.go`, `traffic_mirror.go`, and `elastic_ip.go`, which is also the file for public IPs.

The test for `<feature>.go` is `<feature>_test.go`, right next to it. Name a file after its feature. `misc`, `common`, `e2e_` and `audit_` say nothing and aren't allowed.

## 4. What is in a folder

The interface, `services/<capability>/`:

```
driver/driver.go        the interface
driver/<feature>.go     more of it, one file per feature
<x>engine/              the interface as a real engine sees it (a few services)
```

The provider, `providers/<cloud>/<service>/`:

```
<service>.go            the store, create, read, update, delete
<feature>.go            one file per feature
tags.go                 tags, if the service has them
clone.go                helpers that copy values
clone_gen.go            generated
intercept_gen.go        generated
```

The HTTP side, `server/<cloud>/<service>/`:

```
handler.go              the routes and where each call goes
types.go                the JSON or XML types
errors.go               the error codes of this service, if it has its own
<feature>.go            one file per feature
```

The parts that every service shares, `server/` and `server/<cloud>/`:

```
server.go  router.go  route.go   server/: the server, the router, a route
pipeline.go  gates.go            server/: the stages of a request
<cloud>.go                       the list of handlers of this cloud
gates.go                         what this cloud does in each stage
<stage>.go                       one file per stage, such as authenticate.go or locks.go
data_plane_scope.go              Azure: how a data request names its parent
```

### Only interfaces in `services/`

A folder in `services/` has a `driver/` package and no other code. Don't write a type there that wraps a driver. Rules belong in the provider, and what should happen on every call belongs in an interceptor.

A few packages are different, and tests know them by name. If you add one, add it to the list in the test and here:

- `resourcediscovery` lists the resources of a provider, and `cloudformation` creates the resources of a template. Both use the drivers of other services.
- `scope`, `pricing`, `cost` and `azureidentity` are helpers. `cost` also has a `driver/` for the query of Azure Cost Management.
- The engine views: `cache/cacheengine`, `compute/computeengine`, `container/containerengine`, `relationaldb/dbengine`, `serverless/funcengine` and `storage/storageengine`.

Code that several providers share goes to `internal/`, such as the alarm rules in `internal/monitoring` or the ARM templates in `internal/armtemplate`. What works across all services goes to `features/`: the interceptors, `topology`, `vcr` and `timetravel`.

## 5. When a service gets big

Give a new service subfolders if a part of it has its own API and its own state, or more than about five files. Use the same folder name in each layer.

Leave the big old providers flat, such as `providers/aws/vpc` and `providers/azure/databricks`. In Go a folder is a package, and all their parts share one lock. To split them you would have to change how they lock, and one file per feature is easy enough to read.

## 6. Where new code goes

For a **new resource** in a service that exists:

1. Add the methods to the interface in `driver/`.
2. Add `<feature>.go` to the provider and to the server, each with its test.
3. Run `go generate ./...`. It writes `intercept_gen.go`, `clone_gen.go` and the coverage pages. Never edit those by hand.

For a **new service**:

1. Write `services/<capability>/driver/driver.go`.
2. Write `providers/<cloud>/<service>/` and `server/<cloud>/<service>/` for each cloud that has it.
3. Create it in the factory, `providers/<cloud>/<cloud>.go`, and add the handler in `server/<cloud>/<cloud>.go`. Call `SetMonitoring` there if it has metrics.
4. Run `go generate ./...`.

[Adding an operation](architecture-details.md#adding-an-operation) shows the code, step by step.

## 7. Old names

Some files are older than these rules. They're listed in `internal/archguard/testdata/file_names.txt` and `same_file_name.txt`. The lists may only get shorter: when you rename a file, delete its line, and never add one.

Rename one service per pull request and change nothing else in it. Many branches touch the same files, and a big rename would get in everybody's way.

The `Structure` job in CI runs `TestGuardStructure`. It fails if:

- a folder repeats the name of its cloud
- there is an unknown folder in `providers/`, `server/` or at the top level
- a file is left where a package used to be, such as `services/kubernetes`
- a new file is called `misc`, `common`, `e2e_...` or `audit_...`
- a new file in a provider has no file of the same name in `server/<cloud>/`

## 8. Where tests go

A test of a provider or a handler sits next to the code. The others have places of their own:

- With real SDKs and CLIs, against `serve` and the image: `cmd/cloudemu/<feature>_test.go`
- With Terraform: `contrib/terraform/`
- Of the Go library as a whole: the root folder
- Of the in-process server: `internal/compat`
- Of the architecture rules: `internal/archguard/`

And their helpers and data:

- `internal/servetest/` starts servers and has the ports, TLS and the admin client. It uses only the standard library, so `contrib/terraform` can import it.
- `internal/servetest/runcheck/` has the lists of rows that CI expects.
- `internal/platformcheck/` type-checks the CLI for every platform a release ships. CI runs it on a pull request.
- `internal/sdkconfig/` has the SDK clients, `EnsureGCPProject` and `EnsureAzureSubscription`. `cmd/cloudemu/clients_test.go` has thin wrappers around them.
- `persist/persisttest/` moves state through a snapshot in a test.
- `testdata/errors.golden` next to a handler has the expected error answers. For the real-user tests they are in `cmd/cloudemu/testdata/errors/<row>.golden`.
- `persist/testdata/snapshot_keys.golden` has the expected snapshot keys.

[Testing like a real user](real-user-tests.md) explains how to write and run them.
