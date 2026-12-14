import {
  S3Client, CreateBucketCommand, PutObjectCommand, GetObjectCommand,
} from "@aws-sdk/client-s3";
import {
  SQSClient, CreateQueueCommand, SendMessageCommand, ReceiveMessageCommand,
} from "@aws-sdk/client-sqs";

// Endpoint, credentials and region come from AWS_ENDPOINT_URL,
// AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_REGION.
// forcePathStyle avoids bucket.host DNS names, which a local endpoint lacks.
const s3 = new S3Client({ forcePathStyle: !!process.env.AWS_ENDPOINT_URL });
// The queue URL cloudemu returns names the real AWS host, so keep the SDK on
// AWS_ENDPOINT_URL instead of the host inside the queue URL. Harmless in production.
const sqs = new SQSClient({ useQueueUrlAsEndpoint: false });

const Bucket = "local-dev-bucket-node";
await s3.send(new CreateBucketCommand({ Bucket }));
await s3.send(new PutObjectCommand({ Bucket, Key: "hello.txt", Body: "hello from node" }));
const obj = await s3.send(new GetObjectCommand({ Bucket, Key: "hello.txt" }));
console.log("s3 object:", await obj.Body.transformToString());

const { QueueUrl } = await sqs.send(new CreateQueueCommand({ QueueName: "local-dev-queue-node" }));
await sqs.send(new SendMessageCommand({ QueueUrl, MessageBody: "ping" }));
const { Messages } = await sqs.send(new ReceiveMessageCommand({ QueueUrl, MaxNumberOfMessages: 1 }));
console.log("sqs message:", Messages?.[0]?.Body ?? null);
