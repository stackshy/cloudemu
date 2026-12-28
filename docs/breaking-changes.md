# Breaking changes

This page lists what works differently in the next release, and what you do about it.

If you start the server or container fresh each time and use an SDK, a CLI or Terraform, you probably have nothing to change. Skim the next two sections to be sure. There is more to do in three cases:

- You keep state with `--persist` or in snapshot files. Old files no longer load. See [If you save state](#if-you-save-state).
- You use `--enforce-auth`. It checks more than before. See [With `--enforce-auth`](#with---enforce-auth).
- You import CloudEmu in Go. Many names moved. See [If you use the Go library](#if-you-use-the-go-library).

## If you run the server or Docker

**Azure subscriptions have to exist.** A request in an unknown subscription answers 404 `SubscriptionNotFound`. Name yours with `--azure-subscription`, once per subscription, or put them in a seed file under `azureSubscriptions`. If you repeat the flag, all the values count and the first one is the main subscription.

**AWS regions have to be real.** `serve --region` stops with an error for a region AWS does not have, and a request signed for one gets `Credential should be scoped to a valid region.` Fix the typo in the region name.

**Webhooks arrive after the call returns.** Event Grid, Azure Monitor action groups, Cloud Monitoring channels, Eventarc and Pub/Sub push now send in the background. A test that checks its receiver right after publishing has to wait for the message. A reset, a restore or a stop cancels what is not sent yet.

**A reset or restore can answer 503.** This happens when another request stays busy for more than 5 seconds. Nothing has changed then; try again after the time in `Retry-After`.

**Engines clean up differently.** Deleting a database or cache works even when the real engine behind it does not stop. If containers stay behind, look for `engine teardown failed` in the log.

**Real databases and caches listen on the network with `--host 0.0.0.0`.** The same is true for any other `--host` that is not the loopback address, and for the Docker image. Postgres is then on port 5432, and the caches take the ports from 6379 upwards. Publish them with `-p 127.0.0.1:5432:5432` to keep them on your machine. A cache with an AUTH token now asks for it, and a database user is no superuser any more. [Real engines](real-engines.md#connect-to-a-database-or-cache) has the details.

**`cloudemu net can-connect` follows the rules of each cloud.** Network ACLs, Azure network security groups, Google Cloud firewall policies and OCI security lists count now, so a connection that was a YES can be a NO. The answer names the rule. [Can A reach B?](topology.md) has the details.

**`--latency` slows down gRPC calls too.** Raise the timeout of a gRPC client if it now runs out.

## If you use Terraform or an SDK

SDKs, CLIs and Terraform keep working. You notice a change if you send raw requests, check for exact error codes, or relied on something the real cloud would refuse.

**Errors look like the real ones.** Denied, throttled and unavailable calls used to come back as a plain 500 in many services. They now have the code and status of the cloud, such as `AccessDeniedException`, `ThrottlingException`, S3 503 `SlowDown`, Key Vault 429 or `UNAVAILABLE` on GCP. If a test expects 500, change it to the real error.

**Unknown paths answer 501.** A request for an API that CloudEmu does not have gets a "not implemented" answer in the format of that cloud. It no longer ends up in another service with a confusing 404.

**Metrics age as in the cloud.** Old datapoints are merged into longer periods and later dropped. One-second data in CloudWatch is kept for 3 hours, for example. Azure Monitor keeps 93 days, OCI 90 days and Cloud Monitoring up to 24 months. If a query for old data comes back empty, ask for a longer period.

**Paging tokens from an older version are refused.** This is true for most lists in every cloud, and for queries in Cosmos DB, Firestore and OCI NoSQL. Start the list again.

**Firestore sorts mixed types like Google does.** If one field holds different types, `orderBy` now returns null first, then booleans, numbers, timestamps, strings and the rest. Before, numbers came first.

### AWS

- S3 answers 501 `NotImplemented` to a bucket request with a query parameter it does not know, such as `?inventory` or a cache-buster like `?_=1700000000`. Remove the parameter.
- S3 sends request metrics only for buckets with a metrics configuration. Call `PutBucketMetricsConfiguration` first. `CopyRequests` is gone; copies count in `PutRequests` and `GetRequests`.
- A call goes to the service it was signed for. Auto Scaling `DeletePolicy` no longer reaches IAM, and an action the service does not have gets `InvalidAction`. Sign raw requests for the right service.
- SQS `DeleteMessage` takes only receipt handles that SQS gave you. Others get `ReceiptHandleIsInvalid`. `DeleteMessageBatch` on a missing queue fails as a whole.
- CloudWatch `PutMetricData` refuses more than 1,000 entries and values out of range with `InvalidParameterValue`. Send smaller batches.
- Lambda `CodeSha256` and `CodeSize` cover only the function's own zip, without its layers. For a layer, `CodeSha256` is base64. Publishing a layer from a missing S3 object fails.
- KMS `ImportKeyMaterial` answers `ExpiredImportTokenException` after 24 hours and `InvalidImportTokenException` for a wrong token.
- Savings Plans are the same in every region, because they belong to the account.
- Kinesis allows one open `SubscribeToShard` per consumer and shard. A second one ends the first with `ResourceInUseException`.
- Some error statuses changed: Bedrock `ConflictException` is 400, OpenSearch `ResourceNotFoundException` and `LimitExceededException` are 409, and MSK `UnauthorizedException` is 401.
- S3 `CompleteMultipartUpload` refuses a part list that is not in ascending order with `InvalidPartOrder`. Sort the parts by number.
- A load balancer takes one listener per port. A second one gets `DuplicateListener`.
- STS refuses a `DurationSeconds` below 900 or above the maximum with `ValidationError`.
- S3 buckets are served by the region they were created in, as on AWS. A request for another region gets `PermanentRedirect` with the right one in `x-amz-bucket-region`, and a bucket created with a `LocationConstraint` is in that region. Use a client for the region of the bucket.
- Revoking a security group rule that does not exist fails with `InvalidPermission.NotFound`, except in the default VPC.
- CloudTrail also shows failed calls, with `errorCode` and `errorMessage`. Filter them out if you count events.

### Azure

- Every request to Resource Manager needs an api-version. Without one you get 400 `MissingApiVersionParameter`. With `curl`, add `?api-version=...`. Key Vault asks for one too.
- The api-version has to be one the resource type really has. Others get 400 `NoRegisteredProviderFound`. An unknown namespace is 404 `InvalidResourceNamespace`, and an unknown type 404 `InvalidResourceType`.
- `GET /subscriptions/{id}/providers` lists all resource providers of Azure with their real versions. Before, it was a short list.
- The kubeconfig of an AKS cluster with `aadProfile` runs `kubelogin`, as on Azure. Use `az aks get-credentials --admin` if you need a token in the file. With `disableLocalAccounts` that one is refused.
- Creating or changing something in a resource group that is being deleted answers 409 `ResourceGroupBeingDeleted`. During a move it is 409 `ResourcesBeingMoved`. Wait until the first operation is done.
- A change the state of a resource does not allow is 409 `Conflict`. The code was `PreconditionFailed`, which now only comes with a 412 for an outdated etag. Deleting an attached disk is 409 `OperationNotAllowed`, attaching a disk another VM has is 409 `ConflictingUserInput`, and a NAT gateway with a public IP that is in use is 400 `PublicIPAddressInUse`. Adjust code that compares these codes.
- A VM needs a network interface that exists.
- Cosmos DB checks `If-Match` on upserts and answers 412 when the document has changed. Read it again and retry. Documents also expire by their TTL.
- Kusto needs a cluster, database and table that exist: 404 for the cluster, 400 for the other two. Create them first.
- Each Databricks workspace has its own clusters, jobs, files, secrets, tokens and users. Catalogs are shared by the workspaces of one region. Use the host of the workspace you mean; an unknown one answers 404.
- What-If shows a resource it cannot read as `Unsupported`, where it said `Create`.
- The Activity Log has a `Started` event and a `Succeeded` or `Failed` event for each write, and names operations after the innermost resource, such as `Microsoft.Network/virtualNetworks/subnets/write`. Adjust filters that count events or match names.
- More kinds of resources show up in resource lists and in Resource Graph, so counts can go up.
- A SAS token for a queue or a table is held to its permissions, its time window and its table, and one that names a stored access policy to the limits of that policy. A SAS token for a container or a queue cannot create or delete it. Sign one with the permissions you need, or use the account key.
- Azure Blob requests with `snapshot` or `versionid` no longer act on the live blob. Copy, delete and read properties use the snapshot or version you name. A delete of a snapshot with `x-ms-delete-snapshots` gets 400. Tier, tags, block lists, page ranges and immutability of a snapshot or an earlier version answer 501, because the emulator keeps them for the live blob only.

### Google Cloud

- Every project has a network called `default`, with its subnetworks and firewall rules. Creating one with that name answers 409. Use the existing one, or delete its firewall rules and then the network first.
- An instance whose network or subnetwork does not exist gets 404. A firewall priority outside 0 to 65535 gets 400.
- A failed precondition is 400 `FAILED_PRECONDITION`, and an outdated etag is 409 `ABORTED`. Both were 409 `conditionNotMet` in most services. An outdated Compute Engine fingerprint is 412, and a Compute Engine resource in use is 400.
- Compute Engine and Cloud Storage errors have no `error.status`. Read `error.code`.
- Polling an operation that nobody started answers 404. It used to say done.
- Alert policies with threshold and absence conditions now really fire and notify their channels.
- `timeSeries.list` returns one point per minute for the metrics CloudEmu makes itself, instead of one per request.
- A project with a lien cannot be deleted. The call answers 400 `FAILED_PRECONDITION` until you delete the lien.
- An instance on a custom mode network needs a subnetwork. Without one you get 400 `invalid`; it used to run anyway. Name the subnetwork, or use an auto mode network.
- A deleted project is gone for good after 30 days, with its resources, and can no longer be restored. Its id stays taken. AlloyDB, Artifact Registry, Cloud Run, Cloud SQL, FCM, GKE and Memorystore resources stay.

### OCI

- A missing bucket is 404 `BucketNotFound` and a missing object 404 `ObjectNotFound`, instead of `NotAuthorizedOrNotFound`.
- `ListObjects` takes an object name as `start`, and `nextStartWith` is an object name too. There is no `opc-next-page` header.
- `PostMetricData` refuses points that are two hours old or 10 minutes ahead, more than 20 dimensions and more than 50 streams with 400 `InvalidParameter`.
- Alarms fire on their own once `pendingDuration` is over, without another `PostMetricData`.
- Deleting a compartment answers 202 with a work request. If anything is still in the compartment, the work request fails, says why under `/workRequests/{id}/errors`, and the compartment is `ACTIVE` again. Empty it first. It used to answer 204 or 409.
- A deleted compartment can still be read. Its state is `DELETED` and its name gets a random suffix, so you can use the name again.
- A request that names a compartment that does not exist or is deleted gets 404 `NotAuthorizedOrNotFound`, also for lists and in Identity and Monitoring.

### Kubernetes and OpenShift

- Kubernetes errors read as they do from a real API server, for example `configmaps "x" not found`.
- The OpenShift login checks passwords, even without `--enforce-auth`. For ARO, use `kubeadmin` with the password from `az aro list-credentials`. Other users need an htpasswd identity provider. A wrong password gets 401. With the mapping method `claim`, the default, a first login is refused when a user of that name belongs to another identity provider.

### With `--enforce-auth`

- **Azure Storage** takes the account keys and the SAS tokens signed with them. A wrong key or a changed SAS token gets 403 `AuthenticationFailed`. An Entra token has to be for `https://storage.azure.com`. A table SAS token with a key range opens only the entities in that range. No SAS token reads or sets an access policy (`comp=acl`), blob tags need the permission `t`, deleting a blob version needs `x`, and an immutability policy or legal hold needs `i`. A token with `c` but no `w` creates blobs, blocks and snapshots, but cannot replace or change a blob. A token for one snapshot or version opens only that one and writes nothing. A public container does not show the tags of its blobs. A container of a storage account with `allowBlobPublicAccess: false` cannot be made public. The answer is 409 `PublicAccessNotPermitted`. A SAS token needs an expiry time, and one for a single address works only from there. To copy a blob you also need access to the source.
- **Azure Key Vault and Cosmos DB** refuse an Entra token for another service, such as Resource Manager. Ask for one for `https://vault.azure.net` or `https://cosmos.azure.com`. Cosmos DB also takes its master keys.
- **Azure Event Grid** refuses an Entra token for another service. Ask for one for `https://eventgrid.azure.net`. A topic or a Cosmos DB account with `disableLocalAuth` no longer takes its keys, only an Entra token.
- **Azure Container Registry** takes only the access tokens it issued itself. The SDK gets one by itself. With `curl`, post your Entra token to `/oauth2/exchange` and the answer to `/oauth2/token`.
- **OCI** needs requests signed with an API key that a user uploaded, or the admin token.
- **Kubernetes** needs the token from the cluster's kubeconfig, or the admin token. For EKS and GKE, get a token the normal way, such as `aws eks get-token`; the fixed cluster token does not work there. Download old kubeconfigs again.
- **AWS access keys** set to `Inactive` are refused with `InvalidClientTokenId`. Set the key back to `Active` to use it.
- **AWS session policies** count: a session from `AssumeRole` or `GetFederationToken` with `Policy` or `PolicyArns` can do only what both its role or user and that policy allow.
- **ECR** takes the user `AWS` and the password from `GetAuthorizationToken`, which is valid for 12 hours. A SigV4 signature no longer works for the registry. The caller needs IAM permission for the ECR actions, such as `ecr:PutImage`.
- **SQS and other query calls** are checked as the action of their own service, so SQS needs `sqs:SendMessage`.
- **ROSA** (the OpenShift Cluster Manager API) takes the admin token or an access token from its token endpoint, not an AWS signature. Seed offline tokens with `ocmOfflineTokens`.
- **Bigtable admin calls** over gRPC need an emulator token.

## If you save state

**State files and snapshots from older versions do not load.** With `--persist`, the server stops at the start and names the file; it changes nothing. There is no conversion. Move or delete the file and its `<state-file>.d` directory, start empty and create your data again, best from a [seed file](standalone-server.md#resetting-state-between-tests-_cloudemu).

**The state is now a small file and a directory.** `--state-file state.json` also makes `state.json.d` next to it. Copy or move both together. In Docker, mount the directory that holds them, not the single file. If a tool of yours read the state file, give it the output of `cloudemu snapshot save` or `GET /_cloudemu/snapshot`.

**The snapshot format changed.** A snapshot starts with `"format": "cloudemu-snapshot"` and `"formatVersion": 6` in place of `schemaVersion`. Services are at `providers.<provider>.<service>.state`, and file contents are in `bodies`. A file edited by hand does not load.

**A damaged file stops the server.** It used to start empty and overwrite the file. Two servers can't share one state file either.

**A restore works completely or not at all.** If something does not fit, you get 400 with the reasons in `failures`, and the running state stays. This includes a service this version does not know, and a cloud you did not start. To load a snapshot, start the server with the `--providers` it was saved with.

**Failed saves are visible.** `/_cloudemu/health` answers 503 until a save works again, and the server exits with an error if the last save fails. Check this if a script or health check watches the server. Saving can also answer 503 when the server is very busy; try again.

**Snapshots hold more secrets.** Tokens, temporary AWS credentials, the private key of the Kubernetes CA and some database passwords are in the file, so that logins and kubeconfigs work after a restart. Do not share a snapshot that has secrets you care about.

**`--persist-metadata-only` brings objects back empty.** Their size is 0 and their ETag is that of an empty object. Uploads that were in progress come back without their parts.

**`--storage=localfs` has a new layout.** It does not read a `--storage-dir` from an older version. Use an empty directory and upload the files again.

## If you use the Go library

Four changes touch most code.

**The wrapper packages are gone.** `storage.NewBucket`, `compute.NewCompute`, `database.NewDatabase` and the others in `services/<service>` no longer exist, and neither do `WithRecorder`, `WithMetrics`, `WithRateLimiter`, `WithErrorInjection` and `WithLatency` of these packages. Call the provider directly. To record, limit or break calls, pass interceptors:

```go
clock := config.RealClock{}
rec := recorder.New(clock)
cloud := cloudemu.NewAWS(config.WithInterceptors(rec))
// then cloud.S3, cloud.EC2, ...
```

**Provider fields have a new type.** `cloud.S3` is a `*s3.API`, no longer a `*s3.Mock`. Methods work as before. If a function of yours needs the mock, pass `cloud.S3.Mock`; calls on it skip the interceptors.

**A server needs its drivers.** `NewFromProvider` sets everything, so prefer it. If you fill `Drivers` by hand, a service you leave out is not served, where some used to get an empty store. `server.New` now takes the gates and all handlers and returns an error; `server.MustNew` panics instead.

**Clocks are explicit.** `recorder.New`, `metrics.NewCollector`, `ratelimit.New` and `chaos.New` panic without a clock, and `timetravel.New` and recording with `vcr.New` fail without one. A provider's `New` needs options from `config.NewOptions`.

Some calls also behave differently from Go, because they follow the same rules as the server:

- `awsserver.NewFromProvider` keeps separate state for each region. Use one region in your client to see the provider's own data.
- Deleting an Azure resource group deletes everything in it. Deleting a resource takes its tags, locks and diagnostic settings along.
- Role assignments, VMs, disk encryption sets, Pub/Sub messages and metrics are checked, so bad input returns an error.
- `DeleteZone` of Cloud DNS refuses a zone that still has records.
- Queries in Cosmos DB, Firestore and OCI NoSQL tell the string `"5"` from the number 5. Cosmos DB also enforces unique keys and TTLs.
- `topology.CanConnect` needs a networking service that implements `driver.PacketRules`. Without it you get `Unimplemented`.
- The network security group of an Azure subnet is in `SubnetInfo.NetworkSecurityGroupID`, not in a tag.
- A storage engine of your own gets a random `Version` with every `Put` and `Copy`, and `Delete` can come later than the delete of the object.
- An upload to `cloud.GCS` or a publish to `cloud.PubSub` from Go also reaches functions, Eventarc triggers and notifications. These deliveries skip the interceptors, so a recorder does not see them.
- Chaos, recording and latency now also reach the namespaces of Azure Event Grid, and the instance templates, instance groups and project settings of Compute Engine.
- `config.WithLatency` really delays calls. It did nothing before.
- A server you build by hand with `RPRegistration` needs the methods of `rpregistration/driver.Catalog`. `cloud.RPRegistration` has them.
- `Close` of a provider leaves the engines you passed in open. [Close them yourself](real-engines.md).
- Calls on `cloud.S3` send no request metrics.
- `DeleteCompartment` of OCI returns no error for a compartment that is not empty. Read `DeleteFailure` of the result.

### Renamed and removed names

The old name comes first, then what to use instead. Many methods also take a `context.Context` first now; the compiler shows you where.

**server**
- `Server.Register`, `Handlers`, `SetPreDispatch`, `SetAround`, `SetObserver`, `SetHandlerObserver`, `SetNotImplemented`, `SetRouter`: use `server.Gates` and `server.New`
- `Handler.Matches`: `Routes() []server.Route`
- `Server.Match`: `Server.Resolve`

**server/aws**
- `RegionMux`, `RegionEntry`, `NewRegionMux`: `RegionSet`
- `Drivers.STS`: the `Sessions` driver, not a bool. `STSSessions`, `Identities` and `sts.SessionStore` are gone
- `Drivers.SavingsPlans`: a driver, not a bool
- `Drivers.ReservedInstances`: gone, part of the compute driver
- `Drivers.OCM`: a `*server.Server` from `openshift.NewServer`
- `emr.NewWithDriver`: `emr.New`. `eks.ServingTLSConfig` and `cloudwatch.SetIPAMMetrics` are gone

**server/azure**
- `Drivers.HandlerState`, `HandlerStateStore` and the package `providers/azure/handlerstate`: gone
- `deployments.SetRegistrar`, `SetLockCheck`: pass the registrar to `deployments.New`
- `resourcegroups.ResourceGroupPurger`, `ResourceMover`, `IDRekeyer`, `SetPurgers`, `SetMovers`, `SetMoveObserver`, `SetLockChecker`: gone, use `Drivers.ResourceGroups`
- `New` of the Databricks, Event Hubs, Synapse, Monitor and Application Insights handlers takes a driver

**server/gcp and server/oci**
- `SetPublisher`, `SetFunctionInvoker`, `SetTriggerDeliverer`, `PublishToTopic`, `PublishMessage`, `PublishEvent`, `InvokeForTopic`, `InvokeForObjectEvent` and `DeliverPubSub` of the handlers: the provider has them now
- `DriversFromWithAlloyDB`: `DriversFrom`
- `iam.WithTokenStore`: `WithAccessTokens`. `oauth.Store`: `cloud.OAuth`
- `lro.Registry`, `SetOperationRegistry`, `opmeta`: `Drivers.Operations`
- OCI `Drivers.WorkRequests`, `workrequest.New`, `workrequest.Store`: `Drivers.Operations`

**server/serverkit and server/serveflags**
- `AzureSubscription`: `AzureSubscriptions`, a list
- `App.Rebuild` also returns warnings and an error

**persist and features/timetravel**
- `ExportAll`, `Export`, `WriteFile`: `persist.Freeze` and `Frozen.WriteBundle`
- `RestoreAll`, `Restore`, `ReadFile`, `Decode`: `persist.RestoreBundle`, or `ReadBundle` and `Apply`
- `RestoreAllWithFactory`: `persist.Apply`
- `Snapshot`, `ProviderState`: `persist.Capture`
- `SchemaVersion`: `Format` and `FormatVersion`
- `Options.IncludeAssets`: `Options.IncludeBodies`
- `timetravel.CaptureFunc` and `RestoreFunc` work on a `*persist.Capture`
- `GlobalSnapshotServices`, `RegionalSnapshotServices`: `SnapshotServices`, which also returns an error

**features/chaos, inject, recorder, metrics and quota**
- `chaos.Wrap*`: `config.WithInterceptors(engine)`, which covers every call of the service
- `Scenario` has `EffectOn(now, *config.Call)`, and `Engine.Check` and `Injector.Check` take a `*config.Call`
- `Injector.Set` and `Remove` take an `inject.Rule`, and `Recorder.Record` a `recorder.Call`
- `metrics`: `All` and `Results` return one series per name and labels
- `features/quota`: `cloud.ServiceQuotas`, with `SetQuota` for `Set` and `SetQuotaValue` for `SetOverride`

**config**
- `StorageRef` and `StorageObject` have a `Namespace`. Your own `StorageEngine` must make it part of the address

**Kubernetes**
- `services/kubernetes`: `providers/kubernetes`
- `APIServer` is no `http.Handler`: serve it with `server/kubernetes.New(api)`
- `StubToken`, `NewGate`, `Gate`, `NewListener`: gone, use `server/kubernetes.NewServer`
- `RenderKubeconfig` also takes the cluster token and the CA
- `SetAdmissionHTTPClient` can't be called from outside this module any more

**AWS providers and drivers**
- `APIError` types and `driver.ExceptionOf`: `errors.ReasonOf(err)`, `errors.GetCode(err)` and `errors.DetailOf[T](err)`. The same goes for `cloudformation` `ExceptionError` and `NewException`
- `elasticache.Fault`, `ModelError` of `sagemaker/driver`, `ResourceError` of `efs/driver` and `bedrockagentruntime/driver`, `NotFoundError` of `memorydb/driver`, `ValidationError` of `emr/driver`: `errors.ReasonOf(err)` and `errors.DetailOf[T](err)`
- `EC2.ReservedInstances()` and the `RI...` types: methods on `cloud.EC2`, such as `PurchaseReservedInstancesOffering`
- `SetInstanceVPC` (also Azure and GCP): `SetSubnetResolver` or `SetNetworkLookup`
- `SetHTTPClient` of API Gateway, EventBridge and SNS can't be called from outside this module any more, and `HTTPDoer` is gone
- `ValidateReplicationGroupSettings`, `CheckSecurityGroups`: `CheckReplicationGroupSettings`
- `cost.RangeCommitments`: `ListReportCommitments`
- `providers/aws/eks/driver`: `services/eks/driver`
- `providers/aws/ssm/driver`: `services/parameterstore/driver`
- `QueryInput.ScanForward`: `SortDescending`
- `PageOrdered`, `PageByKey`, `SortByFields` of the database driver: gone

**Azure providers**
- The namespace methods of Event Grid take a context and an `EventGridRef` and return errors. Their types are in `services/eventbus/driver`, named `EventGrid...`
- An outdated etag of Azure DNS, API Management, Table Storage and Cosmos DB is `errors.Aborted`, not `errors.FailedPrecondition`
- `PurgeResourceGroup`, `PurgeComputeResourceGroup`: `Purge(ctx, scope.Scope)`
- `EvictTree`: `PurgeTree`. `RecordMove`: `ResourceGroups.Move`
- `SetNICAttacher`: `SetNetworkInterfaces`
- `LogAnalytics.ARM()`: methods on `cloud.LogAnalytics`
- Event Grid `PublishInBackground`: `PublishResourceEvents`. `EnsureSystemDeliveryBus`, `PutSystemDeliveryRule`, `DeleteSystemDeliveryRule` and `SetKeySource` are gone
- `StorageAccountRef.Legacy` and the Cosmos DB `Clock` method: gone
- Databricks data plane methods take a workspace ID after the context, `""` for the default one

**GCP and OCI providers**
- The reads of instance templates, instance groups and project settings in `providers/gcp/compute` take a context and return a `NotFound` error, not `false`. Their types are in `services/compute/driver`, named `GCP...`
- `CreateSecurityGroup`, `DescribeSecurityGroups`, `DeleteSecurityGroup` for Compute Engine rules: `InsertGCPFirewall`, `ListGCPFirewalls`, `DeleteGCPFirewall`
- Filestore `Create`, `Get`, `List`, `Patch`, `Delete`: `CreateInstance`, `GetInstance`, `ListInstances`, `UpdateInstance`, `DeleteInstance`
- `RegisterDatabase`, `DropDatabase`, `RegisterAdminState`: `CreateFirestoreDatabase` and the calls next to it
- Pub/Sub handler `Close`, `Tick`, `SetPushDeliverer`: `Close` and `Tick` of `cloud.PubSub`
- Cloud Asset `FeedOutput`: `FeedOutputConfig`
- OCI `SetScope`: `ChangeCompartment`. `TagCompartmentID` and `LaunchedResourceIDs` are gone
- OCI Object Storage `ServiceError`: `errors.ReasonOf(err)`

Types that were in `providers/<cloud>/<service>` are often in `services/<service>/driver` now. If a type is missing, look there first.
