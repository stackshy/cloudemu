# Service integrations

Upload a file to S3 and a message lands in your queue. Publish to a topic and a function runs. These chains work in CloudEmu as they do in the cloud. You configure them with the normal API calls and there is nothing to switch on.

Here is S3 sending an event to SQS:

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

If a function is part of your chain, know that it doesn't run your code by default. It answers with the payload it got. Use the [engines image](real-engines.md) to run the code for real.

## AWS

| From | To |
|---|---|
| S3 events | SQS, SNS, Lambda |
| SNS | SQS, Lambda, HTTP endpoints. An HTTP endpoint has to confirm its subscription first. Emails and SMS are accepted, but nobody gets them |
| EventBridge rules | SQS, SNS, Lambda, Step Functions, and API destinations over real HTTP |
| SQS, Kinesis, DynamoDB Streams | Lambda, through an event source mapping |
| Lambda, called asynchronously | the dead-letter queue and the success and failure destinations |
| Step Functions | Lambda, SQS, SNS, DynamoDB items, other state machines, activities |
| API Gateway | Lambda and HTTP backends |
| CloudWatch alarms | SNS. The server looks at alarms every second (`--tick-interval`) |
| CloudWatch Logs subscription filters | Lambda |
| EC2, ECS, ECR, Batch, Glue, SageMaker, SSM, CodeArtifact, Step Functions, CloudWatch | events on the default EventBridge bus |

To call a stage of a REST API, use `http://localhost:4566/restapis/{apiId}/{stage}/_user_request_/{path}`.

Some services also work together without events. CloudFormation creates real resources in the other services. Secrets Manager and SSM encrypt their values with KMS, so a disabled key makes them unreadable. CloudTrail records your calls.

Regions are separate, as in AWS. What you create in `eu-west-1` doesn't show up in `us-east-1`. Only global services such as IAM, Route 53, CloudFront and Global Accelerator are the same everywhere.

## Azure

| From | To |
|---|---|
| Event Grid | Service Bus, Storage queues, Functions, webhooks |
| Blob Storage | Event Grid and Functions |
| Storage queues, Service Bus, Cosmos DB | Functions |
| Monitor alerts | the webhooks of an action group |

ARM template deployments create real resources too, with validate and what-if. The Activity Log records what you change, and management locks stop you from deleting what they protect.

## GCP

| From | To |
|---|---|
| Pub/Sub | push endpoints over real HTTP, and Cloud Functions. Filters apply |
| Cloud Storage events | Pub/Sub, Cloud Functions, Eventarc |
| Eventarc | Cloud Functions, Cloud Run |
| Monitoring alerts | Pub/Sub and webhooks |

Cloud Audit Logs record the calls that change something.

## What doesn't happen

- Nothing runs on a schedule. EventBridge schedule rules, EventBridge Scheduler and Cloud Scheduler keep your schedules but never fire them. Cloud Tasks keeps its tasks and doesn't send them.
- Secrets Manager doesn't call your rotation function.
- Event Grid doesn't deliver to Event Hubs or hybrid connections.
- An expired DynamoDB item disappears from reads, but there is no delete event for it.
