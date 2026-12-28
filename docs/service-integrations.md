# Service integrations

cloudemu wires services together the way the cloud does, so event-driven flows run in server mode without extra setup.

## AWS

| Flow | Notes |
|---|---|
| S3 event notifications to SQS, SNS and Lambda | Configured with `PutBucketNotificationConfiguration` |
| SNS to SQS, Lambda and HTTP endpoints | An HTTP endpoint has to confirm its subscription first, as on AWS. Email and SMS subscriptions are accepted but nothing is sent |
| EventBridge rules to SQS, SNS, Lambda and Step Functions | API destinations make real outbound HTTP calls, with OAuth connections |
| Lambda event source mappings | SQS, Kinesis and DynamoDB Streams. Async invokes route to DLQs and OnSuccess/OnFailure destinations |
| Step Functions | Executes ASL: Choice, Map, Parallel, Retry/Catch and intrinsic functions. Task states invoke Lambda |
| API Gateway REST APIs | `AWS_PROXY` integrations invoke Lambda; HTTP integrations proxy requests. Invoke a stage at `http://localhost:4566/restapis/{apiId}/{stage}/_user_request_/{path}` |
| CloudFormation | Creates stacks from the emulated services, with change sets, rollback and exports |
| CloudWatch | About 25 services publish metrics automatically. Alarms are evaluated every `--tick-interval` (default 1s) and run their SNS actions |
| CloudTrail | Records the API calls you make (`LookupEvents`) |
| KMS | Secrets Manager and SSM SecureString values are envelope-encrypted; disabling the key makes reads fail |

Without a functions engine, invoking a Lambda function returns the request payload. Run the [engines image](real-engines.md) with `--functions=subprocess` to execute your code.

Regions are isolated: resources created in `eu-west-1` are not visible in `us-east-1`. IAM, Route 53, CloudFront and Global Accelerator are global.

## Azure

- Event Grid delivers to Service Bus, Functions, Storage Queues and webhooks.
- Blob, Queue, Service Bus and Cosmos DB triggers fire Azure Functions.
- Monitor alerts call action-group webhooks.
- ARM template deployments support validate and what-if. Management locks are enforced. The Activity Log records your calls.

## GCP

- Pub/Sub push subscriptions make real HTTP POSTs, and subscription filters apply.
- Pub/Sub and Cloud Storage events trigger Cloud Functions. Eventarc delivers to Cloud Functions.
- Alert policies notify Pub/Sub channels and webhooks. Admin Activity audit logs record your calls.

## Not wired

- EventBridge Scheduler, Cloud Scheduler and Cloud Tasks store schedules but never fire them.
- Secrets Manager rotation does not call a rotation Lambda.
- Expired DynamoDB TTL items are hidden on read rather than deleted.
