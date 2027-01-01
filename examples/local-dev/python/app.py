import boto3

# Plain boto3. The endpoint, credentials and region come from the environment
# (AWS_ENDPOINT_URL, AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_DEFAULT_REGION).
s3 = boto3.client("s3")
sqs = boto3.client("sqs")

bucket = "local-dev-bucket"
s3.create_bucket(Bucket=bucket)
s3.put_object(Bucket=bucket, Key="hello.txt", Body=b"hello from python")
body = s3.get_object(Bucket=bucket, Key="hello.txt")["Body"].read().decode()
print("s3 object:", body)

queue_url = sqs.create_queue(QueueName="local-dev-queue")["QueueUrl"]
sqs.send_message(QueueUrl=queue_url, MessageBody="ping")
msgs = sqs.receive_message(QueueUrl=queue_url, MaxNumberOfMessages=1).get("Messages", [])
print("sqs message:", msgs[0]["Body"] if msgs else None)
