# Services

CloudEmu has 230+ services with 4,500+ operations: 77 AWS, 86 Azure, 60 Google Cloud and 10 OCI services. This page tells you what you can rely on and what is only pretended.

To see whether one operation is there, look into the [list of every operation](coverage/README.md). It's made from the code, so it's always right.

## What you can use

**Files.** S3 on AWS, Blob Storage on Azure, Cloud Storage on Google Cloud, Object Storage on OCI.

**Machines and networks.** EC2 on AWS, Virtual Machines on Azure and Compute Engine on Google Cloud, with networks, firewalls, load balancers and DNS.

**Functions and containers.** Lambda, Azure Functions, Cloud Functions, ECS, Container Apps, Cloud Run, and image registries you can push to.

**Databases.** DynamoDB, Cosmos DB and Firestore with their own query languages. RDS, Azure SQL, Cloud SQL and the caches as resources you manage.

**Messages and events.** SQS, SNS, EventBridge, Kinesis, Service Bus, Event Grid, Pub/Sub and Eventarc.

**Secrets and access.** Secrets Manager, Key Vault, Secret Manager, KMS and IAM. KMS really encrypts and signs.

**Metrics and logs.** CloudWatch, Azure Monitor, Cloud Monitoring and the log services.

**Whole stacks.** CloudFormation, ARM deployments and Step Functions run and create real resources in the other services.

**Data and AI.** Databricks, BigQuery, Glue, SageMaker, Bedrock and Vertex AI, mostly to manage resources.

## They react to each other

Upload a file to S3 and a message lands in your queue. You set this up with the normal calls:

```
   aws s3 cp cat.jpg s3://photos/
              |
              v
        +-----------+   event    +-----------+   message   +------------+
        | S3 bucket | ---------> | SQS queue | ----------> |  your app  |
        |  photos   |            |  uploads  |             |            |
        +-----------+            +-----------+             +------------+
```

```sh
aws s3 mb s3://photos
aws sqs create-queue --queue-name uploads
aws s3api put-bucket-notification-configuration --bucket photos --notification-configuration \
  '{"QueueConfigurations":[{"QueueArn":"arn:aws:sqs:us-east-1:000000000000:uploads","Events":["s3:ObjectCreated:*"]}]}'

echo meow | aws s3 cp - s3://photos/cat.txt
aws sqs receive-message --queue-url http://localhost:4566/000000000000/uploads
```

- `QueueArn` says where the event goes. `000000000000` is the account CloudEmu uses.
- `Events` says which events you want. `s3:ObjectCreated:*` means every new object.

More chains that work:

- **AWS**: SNS to SQS, Lambda and HTTP. SQS, Kinesis and DynamoDB Streams to Lambda. EventBridge to SQS, SNS, Lambda and Step Functions. API Gateway to Lambda. CloudWatch alarms to SNS.
- **Azure**: Blob Storage to Event Grid and Functions. Event Grid to Service Bus, queues, Functions and webhooks. Queues, Service Bus and Cosmos DB to Functions.
- **Google Cloud**: Cloud Storage to Pub/Sub, Cloud Functions and Eventarc. Pub/Sub to HTTP endpoints and Cloud Functions. Eventarc to Cloud Run.

Nothing runs on a schedule. EventBridge schedules, Cloud Scheduler and Cloud Tasks are stored and never fire.

## What isn't real

CloudEmu keeps the state of your resources and follows the rules of the API. There are no machines behind it:

- A virtual machine has a state, an address and metrics, but you can't log in.
- A function answers with its input, a database has no port, and no container starts. [Real engines](server.md#run-real-databases-functions-and-containers) change that.
- Firewalls block nothing. You can [ask whether a connection would work](features.md#can-a-reach-b).
- AI models give made-up answers, and training jobs train nothing.
- BigQuery, Bigtable and Spanner let you manage resources, but hold no data.
- Most things are ready at once. Start the server with `--async-settle` to see `creating` and `pending` first.
- Emails and text messages are accepted and never sent.

## Kubernetes

A cluster has a real API server, controllers and a scheduler, and no containers. A Deployment makes its pods, a Job completes, and a pod that fits on no node stays `Pending` with the reason. So you can test manifests, Helm charts and operators in seconds.

- `kubectl logs` and `exec` answer with a line that says it isn't real.
- RBAC and network policies are stored and block nothing.
- Custom resources work as soon as you create their CRD.
- `--k8s-nodes 4` gives a cluster four nodes. The first one takes no normal pods.
- `--k8s-progression` lets pods start step by step, if your code cares about the way from `Pending` to `Running`.

EKS, AKS, GKE, ROSA and ARO clusters all work like this.

## Search in OpenSearch domains

An OpenSearch Service domain stores your documents and finds them again. Create the domain `shop`, then use its address on CloudEmu:

```sh
aws opensearch create-domain --domain-name shop

curl -X PUT localhost:4566/_opensearch/us-east-1/shop/books/_doc/1 \
  -H 'Content-Type: application/json' -d '{"title":"Go in Action"}'
curl localhost:4566/_opensearch/us-east-1/shop/books/_search \
  -H 'Content-Type: application/json' -d '{"query":{"match":{"title":"go"}}}'
```

Requests to the `Endpoint` of the domain work too, if its host name leads to CloudEmu.

- **Indexes and documents**: `_mapping`, `_settings`, `_refresh`, `_doc`, `_create`, `_source`, `_update`, `_bulk`, `_mget` and `_delete_by_query`.
- **Search**: `_search` and `_count` with `match`, `match_phrase`, `multi_match`, `term`, `terms`, `range`, `exists`, `prefix`, `wildcard`, `ids`, `bool` and `constant_score`.
- **Cluster**: `/`, `_cluster/health` and `_cat/indices`.
- Anything else, such as aggregations, gets a `501` that says what is missing.
- CloudWatch gets the `AWS/ES` metrics of the cluster every minute, and counts each request.
- With `--enforce-auth` a request must be signed, and IAM checks `es:ESHttpGet` and its siblings.

In Go, call the same operations on `cloud.OpenSearch`, such as `IndexDocument` and `SearchDocuments`.

## Oracle Cloud

OCI has ten services so far: object storage, compute, networks, NoSQL, identity, vault, logging, monitoring, notifications and work requests. [Turn it on](connect.md#oracle-cloud) with `--providers`.

- Lists need a `compartmentId`, as in the real OCI.
- If something is missing, you get a `501` that says what.
- With two vaults, CloudEmu can't tell which one a key belongs to. Start it with `--oci-kms-endpoint-domain kms.localhost` and each vault gets its own address.
- Messages of the notification service are kept and not sent.

## Small differences

- Cloud Storage keeps deleted objects for 7 days, as the real one does. That fills your memory if you write a lot. Turn it off with `gcloud storage buckets update gs://BUCKET --clear-soft-delete`.
- An S3 bucket can't be called `admin`, `clusters`, `services` or `tags`, or a few other names, because other AWS services use these paths on the same port.

Many services have a few more. You find them at the end of their page in the [list of every operation](coverage/README.md).
