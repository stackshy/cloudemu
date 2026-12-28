# Services

CloudEmu is a cloud on your own machine. It answers the same API calls as AWS, Azure, Google Cloud and OCI, and it gives you Kubernetes clusters. It has 230+ services with 4,300+ operations: 77 AWS, 86 Azure, 60 Google Cloud and 10 OCI services.

It fits if you want to develop or test code that calls cloud APIs, or try out Terraform before it touches a real account. It doesn't fit if you need to measure speed or run production traffic.

- **Is my API call there?** Look in the [coverage pages](coverage/README.md). They list every service and operation, and they're generated from the code. For a script there is [coverage.json](coverage/coverage.json).
- **Does it start my Lambda?** See [what reaches what](#services-work-together).
- **Is it enough for my test?** See [what isn't real](#what-isnt-real) and [service by service](#service-by-service).

## The services most people start with

**Files.** Object storage is [S3](coverage/aws/s3.md) on AWS, [Blob Storage](coverage/azure/blobstorage.md) on Azure and [Cloud Storage](coverage/gcp/gcs.md) on GCP.

**Machines and networks.** Start virtual machines with [EC2](coverage/aws/ec2.md), [Azure Virtual Machines](coverage/azure/virtualmachines.md) or [Compute Engine](coverage/gcp/gce.md). They live in a network: [VPC](coverage/aws/vpc.md) on AWS, [Virtual Network](coverage/azure/vnet.md) on Azure, [VPC](coverage/gcp/vpc.md) on GCP. In front of them you can put a load balancer ([AWS](coverage/aws/elb.md), [Azure](coverage/azure/lb.md), [GCP](coverage/gcp/lb.md)) and a DNS name ([Route 53](coverage/aws/route53.md), [Azure DNS](coverage/azure/dns.md), [Cloud DNS](coverage/gcp/clouddns.md)).

**Functions and containers.** For functions there are [Lambda](coverage/aws/lambda.md), [Azure Functions](coverage/azure/functions.md) and [Cloud Functions](coverage/gcp/cloudfunctions.md). Containers run on [ECS](coverage/aws/ecs.md) and [App Runner](coverage/aws/apprunner.md), [Container Apps](coverage/azure/containerapps.md) and [Cloud Run](coverage/gcp/cloudrun.md). Images go to [ECR](coverage/aws/ecr.md), [ACR](coverage/azure/acr.md) or [Artifact Registry](coverage/gcp/artifactregistry.md). For Kubernetes, create a cluster in [EKS](coverage/aws/eks.md), [AKS](coverage/azure/aks.md) or [GKE](coverage/gcp/gke.md). ROSA and ARO work too. [Kubernetes](kubernetes.md) has its own page.

**Databases.** [DynamoDB](coverage/aws/dynamodb.md), [Cosmos DB](coverage/azure/cosmosdb.md) and [Firestore](coverage/gcp/firestore.md) store documents and items. SQL servers come from [RDS](coverage/aws/rds.md), [Azure SQL Database](coverage/azure/sql.md), the flexible servers for PostgreSQL and MySQL, and [Cloud SQL](coverage/gcp/cloudsql.md). Caches come from [ElastiCache](coverage/aws/elasticache.md), [Azure Cache for Redis](coverage/azure/cache.md) and [Memorystore](coverage/gcp/memorystore.md).

**Messages and events.** AWS has [SQS](coverage/aws/sqs.md) queues, [SNS](coverage/aws/sns.md) topics, [EventBridge](coverage/aws/eventbridge.md) and [Kinesis](coverage/aws/kinesis.md). Azure has [Queue Storage](coverage/azure/queuestorage.md), Service Bus, [Event Grid](coverage/azure/eventgrid.md) and [Event Hubs](coverage/azure/eventhub.md). GCP has [Pub/Sub](coverage/gcp/pubsub.md) and [Eventarc](coverage/gcp/eventarc.md).

**Workflows and stacks.** Build workflows with [Step Functions](coverage/aws/sfn.md) and APIs with [API Gateway](coverage/aws/apigateway.md). Whole stacks work through [CloudFormation](coverage/aws/cloudformation.md) and ARM deployments, with resource groups, tags and management locks as in Azure.

**Secrets and access.** Keep passwords in [Secrets Manager](coverage/aws/secretsmanager.md), [Key Vault](coverage/azure/keyvault.md) or [Secret Manager](coverage/gcp/secretmanager.md), and keys in KMS on [AWS](coverage/aws/kms.md) and [GCP](coverage/gcp/kms.md). Who may do what is in IAM, on [AWS](coverage/aws/iam.md), [Azure](coverage/azure/iam.md) and [GCP](coverage/gcp/iam.md). [Cognito](coverage/aws/cognito.md) signs in your users.

**Metrics and logs.** Metrics are in [CloudWatch](coverage/aws/cloudwatch.md), [Azure Monitor](coverage/azure/monitor.md) and [Cloud Monitoring](coverage/gcp/cloudmonitoring.md). Logs are in [CloudWatch Logs](coverage/aws/cloudwatchlogs.md), [Log Analytics](coverage/azure/loganalytics.md) and [Cloud Logging](coverage/gcp/cloudlogging.md). [CloudTrail](coverage/aws/cloudtrail.md) records your calls.

**Data and AI.** There are [Databricks](coverage/azure/databricks.md), [BigQuery](coverage/gcp/bigquery.md) and [Spanner](coverage/gcp/spanner.md), and for AI [Bedrock](coverage/aws/bedrock.md), [SageMaker](coverage/aws/sagemaker.md), [Azure AI](coverage/azure/ai.md) and [Vertex AI](coverage/gcp/vertexai.md).

All of them: [AWS](coverage/aws/README.md), [Azure](coverage/azure/README.md), [Google Cloud](coverage/gcp/README.md), [OCI](coverage/oci/README.md).

## Services work together

Upload a file to S3 and a message lands in your queue. Publish to a topic and a function runs. You configure these chains with the normal API calls, and there is nothing to switch on. Here is S3 sending an event to SQS:

```bash
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test

aws s3 mb s3://photos
aws sqs create-queue --queue-name uploads
aws s3api put-bucket-notification-configuration --bucket photos --notification-configuration \
  '{"QueueConfigurations":[{"QueueArn":"arn:aws:sqs:us-east-1:000000000000:uploads","Events":["s3:ObjectCreated:*"]}]}'

aws s3 cp cat.jpg s3://photos/
aws sqs receive-message --queue-url http://localhost:4566/000000000000/uploads
```

The message that comes back is the usual S3 event, with `ObjectCreated:Put` in it.

### AWS

**Files.** When something happens in an S3 bucket, SQS, SNS or Lambda gets the event.

**Topics and queues.** SNS delivers to SQS, Lambda and HTTP endpoints. An HTTP endpoint has to confirm its subscription first. Emails and SMS are accepted, but nobody gets them. SQS, Kinesis and DynamoDB Streams start a Lambda through an event source mapping.

**Events.** EventBridge rules send to SQS, SNS, Lambda, Step Functions, and to API destinations over real HTTP. EC2, ECS, ECR, Batch, Glue, SageMaker, SSM, CodeArtifact, AppFlow, Step Functions and CloudWatch put their own events on the default bus.

**Functions and workflows.** If you call a Lambda asynchronously, its result goes to the success or failure destination, or to the dead-letter queue. Step Functions can call Lambda, SQS, SNS, DynamoDB items, other state machines and activities. API Gateway passes requests to Lambda and HTTP backends.

**Alarms and logs.** CloudWatch alarms send to SNS. The server looks at alarms every second (`--tick-interval`). A subscription filter in CloudWatch Logs sends to Lambda.

To call a stage of a REST API, use `http://localhost:4566/restapis/{apiId}/{stage}/_user_request_/{path}`.

Some services also work together without events. CloudFormation creates real resources in the other services. Secrets Manager and SSM encrypt their values with KMS, so a disabled key makes them unreadable. CloudTrail records your calls.

Regions are separate, as in AWS. What you create in `eu-west-1` doesn't show up in `us-east-1`. Only global services such as IAM, Route 53, CloudFront and Global Accelerator are the same everywhere.

### Azure

Event Grid delivers to Service Bus, Storage queues, Functions and webhooks. Blob Storage sends its events to Event Grid and to Functions.

A Function also starts when a message arrives in a Storage queue or in Service Bus, or when a document changes in Cosmos DB. Monitor alerts call the webhooks of an action group.

ARM template deployments create real resources too, with validate and what-if. The Activity Log records what you change, and management locks stop you from deleting what they protect.

### Google Cloud

Pub/Sub pushes messages to your endpoint over real HTTP, and to Cloud Functions. Filters apply. Cloud Storage events go to Pub/Sub, Cloud Functions and Eventarc, and Eventarc calls Cloud Functions and Cloud Run. Monitoring alerts go to Pub/Sub and webhooks.

Cloud Audit Logs record the calls that change something.

### What doesn't happen

- Nothing runs on a schedule. EventBridge schedule rules, EventBridge Scheduler and Cloud Scheduler keep your schedules but never fire them. Cloud Tasks keeps its tasks and doesn't send them.
- Secrets Manager doesn't call your rotation function.
- Event Grid doesn't deliver to Event Hubs or hybrid connections.
- An expired DynamoDB item disappears from reads, but there is no delete event for it.

## What isn't real

CloudEmu keeps the state of your resources and follows the rules of the API. There is no machine behind them. So these things hold for every service:

- A virtual machine has a state, an address and metrics, but no operating system.
- A function answers with its input, a database server has no port you can connect to, and no container starts. The [engines image](real-engines.md) runs these for real.
- Kubernetes Pods show as running, but nothing runs in them, also with the engines image.
- Some services manage resources but hold no data, such as BigQuery, Bigtable, Spanner and OpenSearch.
- Rules for traffic, such as security groups and firewalls, are stored. They block nothing, but you can ask [whether a connection would work](features.md#can-a-reach-b).
- Most things are ready at once. If you want to see `creating` and `pending` first, start the server with `--async-settle`.
- AI models give made-up answers, and training jobs train nothing.
- Nobody checks who is calling. With [`--enforce-auth`](auth.md) every cloud does, but only AWS checks what the caller may do.
- State is in memory. It's gone when the server stops, unless you [save it](persistence.md).

## Service by service

### Storage and databases

**Cloud Storage** keeps deleted and overwritten objects for 7 days, as the real one does. That costs memory if you write a lot. Turn it off with `gcloud storage buckets update gs://BUCKET --clear-soft-delete`, or with `soft_delete_policy` in Terraform.

**S3** shares its port with the rest of AWS. Some bucket names collide with other services and don't work, such as `admin`, `clusters`, `detector`, `invitation`, `organization`, `restapis`, `services` and `tags`.

**RDS** has no history. A point-in-time restore gives you a copy of the database as it is at that moment. Parameter groups list only the parameters you set, and the option catalog has the common options only.

**AlloyDB and GKE** use the same URLs, so a cluster in one can't have the name of a cluster in the other. To list AlloyDB clusters, use the address `http://localhost:4569/alloydb.googleapis.com/v1/`. The [Terraform page](terraform.md) shows how.

**Memorystore** imports only files that CloudEmu exported. Redis Cluster, Valkey and Memcached are missing, and there is never a maintenance to reschedule.

**ElastiCache** returns `CacheNodes` only when you ask with `ShowCacheNodeInfo`, as AWS does.

**MemoryDB, Keyspaces, Bigtable and Managed Cassandra** let you manage clusters and tables. You can't read or write data.

**OpenSearch** domains have no search engine behind them. **EFS** replicas can't be read.

### Compute and containers

**ECS** places tasks on instances with room for them, and services keep their number of tasks. The deployment circuit breaker and capacity providers are stored and do nothing. More in the [ECS notes](coverage/nongoals/ecs.md).

An ECS container instance is also an EC2 instance that ECS manages. From Go, `EC2.SetManagedResourceVisibility("hidden")` leaves such instances out of `DescribeInstances` unless the call sets `IncludeManagedResources`.

**SSM Run Command** checks the instance and the document, runs nothing and reports success. A broken script succeeds too.

**Public AMIs** in SSM parameters and the **IAM policies** that AWS manages exist when AWS has one of that name. A typo is an error.

### Networking

**Route 53 Resolver** and **VPC Lattice** store everything and route nothing.

**IPAM** works on your one account. Its metrics show the current value and have no history.

On GCP, Cloud NAT is part of a Cloud Router. For a private network you also need addresses and a Service Networking connection. All of them are there.

### Security

**KMS** really encrypts, signs and makes MACs. Grants are stored and not checked. Custom key stores have nothing behind them, and a replica in a second region can't be used there.

**ACM** hands out real certificates, signed by themselves and issued at once. With `--async-settle` they're pending for a moment first.

**WAF** (WAFv2) stores your rules and inspects no traffic.
- `CheckCapacity` is an estimate.
- Lists of managed rule groups and products, sampled requests and traffic statistics are empty.
- A managed rule set is always a `WAFNonexistentItemException`.
- Every update needs the current `LockToken`, as in AWS.

**GuardDuty** finds nothing by itself. Create sample findings to test with.

**CloudTrail** records your calls, and `LookupEvents` finds them. CloudTrail Lake queries finish with an empty result, and there are no insights.

### AWS Config

Config doesn't watch your resources. It knows only what you tell it with `PutResourceConfig`, and the history, the discovered resources and the queries answer from that.

- `SelectResourceConfig` understands a list of fields (or `*`) and one condition, `WHERE resourceType = '...'`. Leave other conditions out.
- An aggregator returns data only if it selects your account and region and an `AggregationAuthorization` for them exists.
- Compliance comes from the evaluations you report. Nothing evaluates a rule for you.
- Conformance packs, also those of an organization, are complete at once.
- Resource evaluations, pending aggregation requests and the detailed status per account in an organization are made up.

### Data and streaming

**Glue** has a working Data Catalog, schema registry, triggers and tags. There is no Spark.
- Runs of jobs, crawlers, workflows and blueprints succeed immediately and do nothing.
- ML transforms, data quality, column statistics, sessions, integrations, the glossary and usage profiles answer with empty results.
- The schema registry doesn't look into a schema. A new version is refused only if the compatibility is `DISABLED`, and `GetSchemaVersionsDiff` gives you no real difference.

**Kinesis** has real shards. You can split and merge them, and `SubscribeToShard` streams for five minutes.

**MSK** clusters have no Kafka brokers. They're active at once, so nothing is refused because a cluster is busy.

**Step Functions** runs your state machine. Only JSONPath works. A definition in JSONata is refused. `Parallel` and `Map` run one branch after the other. There are no Map Runs.

**SES** treats every address as verified, keeps the mail and sends none. Numbers about delivery and reputation are made up.

### Machine learning

**SageMaker, Vertex AI and Azure AI** jobs finish at once without training anything. An endpoint answers with a placeholder. More in the [SageMaker notes](coverage/nongoals/sagemaker.md).

**Bedrock** guardrails react to your own list of denied words and nothing else.

### Databricks

You can manage workspaces and, inside a workspace, clusters, jobs, pools, secrets, repositories, SQL warehouses, users and Unity Catalog. Clusters run no code.

- Private endpoints, private links and network peerings are stored, but they connect nothing. The list of outbound addresses is fixed.
- In Go, the workspace ID `""` means a default workspace that you don't have to create.
- If you delete a workspace, its data goes too.

## Oracle Cloud

OCI has 10 services: object storage, compute, networks, NoSQL, identity, vault, logging, monitoring, notifications and work requests. Your OCI SDK, the `oci` CLI and Terraform can use them. OCI is off by default, so name it when you start the server:

```bash
cloudemu serve --providers aws,azure,gcp,oci      # OCI listens on port 4571
```

Any HTTP client will do for a first look:

```bash
OCI=http://localhost:4571
TENANCY=ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy
NS=$(curl -s $OCI/n | tr -d '"')

curl -X POST $OCI/n/$NS/b -H "Content-Type: application/json" \
  -d "{\"name\":\"photos\",\"compartmentId\":\"$TENANCY\"}"
curl -X PUT $OCI/n/$NS/b/photos/o/cat.txt --data-binary meow
curl $OCI/n/$NS/b/photos/o/cat.txt
# meow
```

The tenancy is also the root compartment. Requests don't need a signature unless you turn on [`--enforce-auth`](auth.md#oci-add-an-api-key).

### The same in every OCI service

- Lists need a `compartmentId`, as in OCI. Only things that live inside something else, such as the objects of a bucket, don't.
- Creating something in a compartment that doesn't exist is a `404 NotAuthorizedOrNotFound`.
- Where OCI works in the background, the answer carries a work request that you can poll. The work itself is already done, so you won't see a table in `CREATING`.
- If you ask for something that isn't there, you get a `501` that says what is missing.
- `/workRequests` has the status, errors and logs of each request.
- Use `freeformTags`. `definedTags` are kept only on buckets. The other services refuse them or leave them out of the answer.

### OCI Object Storage

Buckets, objects and their versions, rename, copy, storage tiers, multipart uploads, pre-authenticated requests, retention and lifecycle rules.

Missing: replication, private endpoints, re-encryption, batch delete, `restoreObjects` (you can read an archived object directly), `makeBucketWritable` and changes to the namespace metadata. The S3 compatibility API isn't there either.

A copy works only within the same region and namespace. A pre-authenticated request for a whole bucket treats `objectName` as a prefix, and you can list with it if you set `bucketListingAction` to `ListObjects`.

A bucket with objects or open uploads can't be deleted. A retention rule that is locked can't be made weaker.

### OCI Compute and Block Volume

Instances and their power actions, shapes, images, VNIC attachments, instance configurations and pools. Volumes, boot volumes, attachments, backups and volume groups.

To launch an instance you need a shape from `ListShapes`, an image or a boot volume, an availability domain and a subnet. A flexible shape takes `shapeConfig` within its limits.

An instance reports the CPU, network and disk metrics of `oci_computeagent` to Monitoring.

You can attach a volume only in its own availability domain, and to several instances only if each attachment is `isShareable`. A boot volume can be moved only while its instance is stopped. Volumes have 50 to 32,768 GB, and `vpusPerGB` is 0, 10, 20 or a step of ten from 30 to 120.

Missing: backup policies, capacity reservations, dedicated hosts, console connections and the Autoscaling API.

### OCI Networking (VCN)

VCNs, subnets, security lists, network security groups, route tables, DHCP options, VNICs, private and public IPs, local peering, and internet, NAT and service gateways.

There are no dynamic routing gateways and no remote peering. Connect two VCNs with local peering gateways.

### OCI Identity

Compartments, users, groups, memberships, API keys and policies.

Policies are kept as you write them. CloudEmu can't judge one with a `where` condition or an unusual resource family, and no request is ever refused because of a policy.

Moving a compartment and the Quotas API are missing.

### OCI Vault

Vaults, keys, secrets and the versions of both. You can encrypt, decrypt, sign and verify.

Encryption is real. AES and RSA keys encrypt, RSA and ECDSA keys sign, and an old ciphertext still decrypts after you rotate the key. The format is CloudEmu's own, though, so the real OCI can't read it. The keys are in your snapshots, so treat a snapshot like a secret.

Nothing is deleted at once. A deletion is scheduled, the resource stays in `PENDING_DELETION`, and nothing removes it later. Until you cancel, its name stays taken.

`exportKey`, automatic key rotation, external keys and `desiredState` are missing.

### More than one OCI vault

A real vault has an address of its own. Here all vaults share the server's address, so with two vaults CloudEmu can't know which one a `CreateKey` or `ListKeys` is meant for. It answers 400.

Give each vault its own host name to fix that:

```bash
cloudemu serve --providers aws,azure,gcp,oci --oci-kms-endpoint-domain kms.localhost
```

The vault then reports addresses like `http://<label>-management.kms.localhost:4571`. These names have to lead to your machine. Many systems don't resolve `*.localhost`, so add a line per vault to `/etc/hosts`, or use a domain that your DNS knows.

If you write the HTTP requests yourself, `?vaultId=` works too.

### OCI NoSQL Database

Tables, indexes, rows and simple queries.

You create and change a table with a DDL statement, and CloudEmu really parses it. It knows the simple types and `JSON`, `NOT NULL`, `DEFAULT`, `PRIMARY KEY` with `SHARD`, a TTL in days, and adding or dropping a column.

It refuses primary keys of more than two columns, `ARRAY`, `MAP`, `RECORD` and `ENUM`, generated and `UUID` columns, a TTL in hours, `MODIFY` and indexes on a JSON path.

A query is `SELECT *` or `DELETE FROM` on one table, with `=` conditions joined by `AND`. Anything else is an error. Prepared statements and usage numbers are missing.

### OCI Monitoring

Metrics, alarms and their history.

An alarm query looks like this:

```text
CpuUtilization[1m]{resourceId = "ocid1.instance..."}.mean() > 80
```

One metric, one threshold, and dimensions with `=` or `!=`. `=~` and `!~` are errors. A more complex query is stored, but the alarm never fires.

Without a `pendingDuration` an alarm fires on the first bad value. In OCI the default is one minute. `suppression` and `overrides` are refused.

### OCI Logging

Log groups and logs, ingestion and search.

A search looks like this:

```text
search "<compartment>/<log group>/<log>" | where <field> = '<value>' and ... | sort by datetime desc
```

You can leave out parts of the target or use `*`. `or`, `not`, comparisons, `summarize` and the other operators are errors, so you never get an empty result by mistake.

Only a `CUSTOM` log takes entries from you. Retention is 30 to 180 days in steps of 30. A log group must be empty before you delete it. Agent configurations and saved searches are missing.

### OCI Notifications

Topics, subscriptions and messages.

A subscription starts as `PENDING` and must be confirmed. The real service mails a token for that. Here you find the token in the answer to `CreateSubscription`:

```bash
curl "$OCI/20181201/subscriptions/<id>/confirmation?token=<token>&protocol=CUSTOM_HTTPS"
```

Nothing is really sent, neither mail nor HTTP. From Go you can read the last 100 messages of a subscription with `Deliveries`.

Topic names are unique in the whole tenancy.

## More notes

For some services there is a longer list of small differences: [API Gateway](coverage/nongoals/apigateway.md), [API Management](coverage/nongoals/apimanagement.md), [AppFlow](coverage/nongoals/appflow.md), [App Runner](coverage/nongoals/apprunner.md), [Batch](coverage/nongoals/batch.md), [Bedrock](coverage/nongoals/bedrock.md), [Bedrock Agents](coverage/nongoals/bedrockagent.md) and their [runtime](coverage/nongoals/bedrockagentruntime.md), [caches](coverage/nongoals/cache.md), [CodeArtifact](coverage/nongoals/codeartifact.md), [event buses](coverage/nongoals/eventbus.md), [Grafana](coverage/nongoals/grafana.md), [Kendra](coverage/nongoals/kendra.md), [KMS](coverage/nongoals/kms.md), [Logic Apps](coverage/nongoals/logic.md), [logs](coverage/nongoals/logging.md), [Network Firewall](coverage/nongoals/networkfirewall.md), [secrets](coverage/nongoals/secrets.md), [Step Functions](coverage/nongoals/sfn.md), [storage](coverage/nongoals/storage.md) and [VPC Lattice](coverage/nongoals/vpclattice.md).
