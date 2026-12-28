# What CloudEmu can do

CloudEmu is a cloud on your own machine. It answers the same API calls as AWS, Azure, Google Cloud and OCI, and it gives you Kubernetes clusters. Your app creates buckets, sends messages and reads tables as it does in production, without an account and without a bill. It has 230+ services with 4,300+ operations.

It fits if you want to develop or test code that calls cloud APIs, or try out Terraform before it touches a real account. It doesn't fit if you need to measure speed or run production traffic.

## What you can point at it

Use your normal tools and change only the address:

- the cloud SDKs, in any language
- the command line tools, such as `aws`, `gcloud` and `az`
- Terraform and OpenTofu ([how](terraform.md))
- `kubectl`, Helm and your own operators ([how](kubernetes.md))
- Go tests, with or without a server ([how](sdk-server.md))

[Connect your app](integration.md) has the lines to change.

## AWS

There are 77 AWS services.

Store files in [S3](coverage/aws/s3.md) and data in [DynamoDB](coverage/aws/dynamodb.md), including transactions and streams. Send messages through [SQS](coverage/aws/sqs.md), [SNS](coverage/aws/sns.md), [EventBridge](coverage/aws/eventbridge.md) and [Kinesis](coverage/aws/kinesis.md). Build workflows with [Lambda](coverage/aws/lambda.md), [Step Functions](coverage/aws/sfn.md) and [API Gateway](coverage/aws/apigateway.md).

Set up [EC2](coverage/aws/ec2.md) machines, [networks](coverage/aws/vpc.md), load balancers, [ECS](coverage/aws/ecs.md) and [EKS](coverage/aws/eks.md) clusters, and [RDS](coverage/aws/rds.md) databases. Whole stacks work through [CloudFormation](coverage/aws/cloudformation.md).

For security there are [IAM](coverage/aws/iam.md), [KMS](coverage/aws/kms.md), [Secrets Manager](coverage/aws/secretsmanager.md) and [Cognito](coverage/aws/cognito.md). For monitoring there are [CloudWatch](coverage/aws/cloudwatch.md) and [CloudTrail](coverage/aws/cloudtrail.md). For AI there are [Bedrock](coverage/aws/bedrock.md) and [SageMaker](coverage/aws/sagemaker.md).

[All AWS services](coverage/aws/README.md)

## Azure

There are 86 Azure services.

Use [Blob Storage](coverage/azure/blobstorage.md), [Cosmos DB](coverage/azure/cosmosdb.md), [Azure SQL](coverage/azure/sql.md), and flexible servers for PostgreSQL and MySQL. Send messages with [Queue Storage](coverage/azure/queuestorage.md), Service Bus, [Event Grid](coverage/azure/eventgrid.md) and [Event Hubs](coverage/azure/eventhub.md).

Set up [virtual machines](coverage/azure/virtualmachines.md), [virtual networks](coverage/azure/vnet.md), [Functions](coverage/azure/functions.md), [Container Apps](coverage/azure/containerapps.md), [AKS](coverage/azure/aks.md) and [Databricks](coverage/azure/databricks.md). Resource groups, ARM deployments, tags and management locks work as in Azure.

[Key Vault](coverage/azure/keyvault.md) keeps your secrets, [Azure Monitor](coverage/azure/monitor.md) your metrics and alerts. [Azure AI](coverage/azure/ai.md) is there too.

[All Azure services](coverage/azure/README.md)

## Google Cloud

There are 60 Google Cloud services.

Use [Cloud Storage](coverage/gcp/gcs.md), [Firestore](coverage/gcp/firestore.md), [Cloud SQL](coverage/gcp/cloudsql.md), [Spanner](coverage/gcp/spanner.md) and [BigQuery](coverage/gcp/bigquery.md). Send messages with [Pub/Sub](coverage/gcp/pubsub.md) and [Eventarc](coverage/gcp/eventarc.md).

Set up [Compute Engine](coverage/gcp/gce.md) machines, [networks](coverage/gcp/vpc.md), [Cloud Functions](coverage/gcp/cloudfunctions.md), [Cloud Run](coverage/gcp/cloudrun.md) and [GKE](coverage/gcp/gke.md) clusters. [Secret Manager](coverage/gcp/secretmanager.md), [KMS](coverage/gcp/kms.md), [Cloud Monitoring](coverage/gcp/cloudmonitoring.md), [Cloud Logging](coverage/gcp/cloudlogging.md) and [Vertex AI](coverage/gcp/vertexai.md) are there as well.

[All Google Cloud services](coverage/gcp/README.md)

## OCI

There are 10 OCI services: object storage, compute, networks, NoSQL, identity, vault, logging, monitoring, notifications and work requests. OCI is off until you [turn it on](oci-services.md).

## Services work together

Upload a file to S3 and your Lambda gets the event. Publish to SNS and the message lands in SQS. Event Grid calls your webhook, and Pub/Sub pushes to your endpoint. Machines report metrics, alarms fire on them, and an audit log records your calls. [All the connections](service-integrations.md)

## Made for tests

- Empty everything with one call, or fill it from a JSON file ([server](standalone-server.md#resetting-state-between-tests-_cloudemu)).
- Save a state and go back to it, or keep it over restarts ([persistence](persistence.md)).
- Make calls fail or slow down to see how your app copes ([chaos](chaos.md)).
- Try IAM policies on AWS with `--enforce-auth` ([auth](auth.md)).
- Find out why one machine can't reach another ([topology](topology.md)).
- See roughly what your setup would cost with `cloudemu cost` ([features](features.md#what-would-this-cost)).
- Move the clock, so a test doesn't wait. This works only from Go ([features](features.md#move-the-clock)).

## Real only with an engine

By default nothing runs behind a resource. A function answers with its input, and a database server has no port you can connect to.

The [engines image](real-engines.md) changes that. It runs your Python and Node.js functions, Postgres, MySQL, Redis and your containers. A virtual machine is then a container that runs its boot script.

## What it doesn't do

- State is in memory. It's gone when the server stops, unless you save it.
- Azure, Google Cloud, OCI and Kubernetes can check who is calling, but not what they may do.
- Pods show as running, but no container starts.
- Schedulers never fire. SNS sends no email or SMS.
- Security groups and firewalls block no traffic.
- AI models give made-up answers, and training jobs train nothing.
- Some services manage resources but hold no data, such as BigQuery, Bigtable, Spanner and OpenSearch.

[Services](services.md) describes the differences one by one. To look for a single operation, use the [coverage pages](coverage/README.md) or, in a script, [coverage.json](coverage/coverage.json).
