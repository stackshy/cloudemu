# Services

CloudEmu emulates more than 200 cloud services. This page helps you find yours, and tells you where it behaves differently from the real cloud.

- **Is my API call there?** Look in the [coverage pages](coverage/README.md). They list every service and operation, and they're generated from the code.
- **Is it enough for my test?** Look in [what isn't real](#what-isnt-real) and [service by service](#service-by-service) below.

[Kubernetes](kubernetes.md) and [Oracle Cloud](oci-services.md) have their own pages.

<a id="master-table"></a>

## The services most people start with

| | AWS | Azure | GCP |
|---|---|---|---|
| Object storage | [S3](coverage/aws/s3.md) | [Blob Storage](coverage/azure/blobstorage.md) | [Cloud Storage](coverage/gcp/gcs.md) |
| Virtual machines | [EC2](coverage/aws/ec2.md) | [Virtual Machines](coverage/azure/virtualmachines.md) | [Compute Engine](coverage/gcp/gce.md) |
| Networks | [VPC](coverage/aws/vpc.md) | [Virtual Network](coverage/azure/vnet.md) | [VPC](coverage/gcp/vpc.md) |
| Load balancers | [ELB](coverage/aws/elb.md) | [Load Balancer](coverage/azure/lb.md) | [Load Balancing](coverage/gcp/lb.md) |
| DNS | [Route 53](coverage/aws/route53.md) | [DNS](coverage/azure/dns.md) | [Cloud DNS](coverage/gcp/clouddns.md) |
| Functions | [Lambda](coverage/aws/lambda.md) | [Functions](coverage/azure/functions.md) | [Cloud Functions](coverage/gcp/cloudfunctions.md) |
| Containers | [ECS](coverage/aws/ecs.md), [App Runner](coverage/aws/apprunner.md) | [Container Apps](coverage/azure/containerapps.md) | [Cloud Run](coverage/gcp/cloudrun.md) |
| Kubernetes | [EKS](coverage/aws/eks.md) | [AKS](coverage/azure/aks.md) | [GKE](coverage/gcp/gke.md) |
| Container images | [ECR](coverage/aws/ecr.md) | [ACR](coverage/azure/acr.md) | [Artifact Registry](coverage/gcp/artifactregistry.md) |
| NoSQL | [DynamoDB](coverage/aws/dynamodb.md) | [Cosmos DB](coverage/azure/cosmosdb.md) | [Firestore](coverage/gcp/firestore.md) |
| SQL | [RDS](coverage/aws/rds.md) | [SQL Database](coverage/azure/sql.md) | [Cloud SQL](coverage/gcp/cloudsql.md) |
| Cache | [ElastiCache](coverage/aws/elasticache.md) | [Cache for Redis](coverage/azure/cache.md) | [Memorystore](coverage/gcp/memorystore.md) |
| Queues and topics | [SQS](coverage/aws/sqs.md), [SNS](coverage/aws/sns.md) | [Queue Storage](coverage/azure/queuestorage.md), Service Bus | [Pub/Sub](coverage/gcp/pubsub.md) |
| Events | [EventBridge](coverage/aws/eventbridge.md) | [Event Grid](coverage/azure/eventgrid.md) | [Eventarc](coverage/gcp/eventarc.md) |
| Secrets | [Secrets Manager](coverage/aws/secretsmanager.md) | [Key Vault](coverage/azure/keyvault.md) | [Secret Manager](coverage/gcp/secretmanager.md) |
| Access | [IAM](coverage/aws/iam.md) | [IAM](coverage/azure/iam.md) | [IAM](coverage/gcp/iam.md) |
| Metrics | [CloudWatch](coverage/aws/cloudwatch.md) | [Monitor](coverage/azure/monitor.md) | [Cloud Monitoring](coverage/gcp/cloudmonitoring.md) |
| Logs | [CloudWatch Logs](coverage/aws/cloudwatchlogs.md) | [Log Analytics](coverage/azure/loganalytics.md) | [Cloud Logging](coverage/gcp/cloudlogging.md) |

All of them: [AWS](coverage/aws/README.md), [Azure](coverage/azure/README.md), [GCP](coverage/gcp/README.md), [OCI](coverage/oci/README.md).

## What isn't real

CloudEmu keeps the state of your resources and follows the rules of the API. There is no machine behind them. So these things hold for every service:

- A virtual machine has a state, an address and metrics, but no operating system.
- A database server, a function or a container runs only with a [real engine](real-engines.md). Without one, a function answers with its input.
- Rules for traffic, such as security groups and firewalls, are stored. They block nothing, but you can ask the [network engine](topology.md) whether a connection would work.
- Most things are ready at once. If you want to see `creating` and `pending` first, start the server with `--async-settle`.
- AI models give made-up answers.

What services do to each other is on the page about [service integrations](service-integrations.md).

## Service by service

### Storage and databases

**Cloud Storage** keeps deleted and overwritten objects for 7 days, as the real one does. That costs memory if you write a lot. Turn it off with `gcloud storage buckets update gs://BUCKET --clear-soft-delete`, or with `soft_delete_policy` in Terraform.

**S3** shares its port with the rest of AWS. A few bucket names collide with other services and don't work: `admin`, `clusters`, `detector`, `invitation`, `organization`, `restapis`, `services` and `tags`.

**RDS** has no history. A point-in-time restore gives you a copy of what the database looks like now. Parameter groups list only the parameters you set, and the option catalog has the common options only.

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

### Azure subscriptions

There is one subscription to start with, `00000000-0000-0000-0000-000000000000`. `--azure-subscription <id>` gives you others in its place, and you can repeat the flag.

<a id="18-kubernetes"></a>

## Kubernetes

EKS, AKS, GKE, ROSA and ARO clusters have a working Kubernetes API. See [Kubernetes](kubernetes.md) for what it can do and the full list of resources.

## More notes

For some services there is a longer list of small differences: [API Gateway](coverage/nongoals/apigateway.md), [API Management](coverage/nongoals/apimanagement.md), [AppFlow](coverage/nongoals/appflow.md), [App Runner](coverage/nongoals/apprunner.md), [Batch](coverage/nongoals/batch.md), [Bedrock Agents](coverage/nongoals/bedrockagent.md) and their [runtime](coverage/nongoals/bedrockagentruntime.md), [caches](coverage/nongoals/cache.md), [CodeArtifact](coverage/nongoals/codeartifact.md), [event buses](coverage/nongoals/eventbus.md), [Grafana](coverage/nongoals/grafana.md), [Kendra](coverage/nongoals/kendra.md), [KMS](coverage/nongoals/kms.md), [Logic Apps](coverage/nongoals/logic.md), [logs](coverage/nongoals/logging.md), [Network Firewall](coverage/nongoals/networkfirewall.md), [secrets](coverage/nongoals/secrets.md), [storage](coverage/nongoals/storage.md) and [VPC Lattice](coverage/nongoals/vpclattice.md).
