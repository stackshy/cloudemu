# Getting started

In five minutes you have a cloud on your laptop with a file in it. You need no account and no credit card.

## 1. Start it

```bash
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

No Docker? Install it with `brew install stackshy/tap/cloudemu`, `pip install cloudemu` or `npm install --save-dev cloudemu`, and run `cloudemu serve`.

Each cloud has a port of its own:

```
   your app  ---->  http://127.0.0.1:4566    AWS
             ---->  https://127.0.0.1:4568   Azure
             ---->  http://127.0.0.1:4569    Google Cloud
             ---->  https://127.0.0.1:4570   Kubernetes
             ---->  http://127.0.0.1:4571    Oracle Cloud (off at first)
```

## 2. Put a file into S3

Open a second terminal and tell the AWS CLI where to go:

```bash
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
export AWS_REGION=us-east-1 AWS_DEFAULT_REGION=us-east-1
```

- `AWS_ENDPOINT_URL` sends every call to CloudEmu instead of AWS. This is the important one.
- The key and the secret can be anything. The AWS CLI only insists on having some.
- The region can be any real AWS region. Some SDKs read the first variable, others the second.

Now use the CLI as always:

```bash
aws s3 mb s3://demo
echo "hello" | aws s3 cp - s3://demo/hello.txt
aws s3 cp s3://demo/hello.txt -
```

The last command prints `hello`. The bucket never left your laptop.

## 3. Start your app

Start your app from the same terminal. A current AWS SDK reads `AWS_ENDPOINT_URL` too, so you don't change any code.

**Careful with old SDKs.** They ignore the variable and call the real AWS. [Connect your code](connect.md) shows how to set the address in code, and how to connect Azure, Google Cloud, Terraform and `kubectl`.

## 4. Start over

```bash
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

Everything you made is gone, in every cloud. Call this between two tests and each one starts clean.

## Where next

- [Connect your code](connect.md): SDKs, Terraform, `kubectl` and Go tests
- [What works](services.md), and what isn't real
- [Break things on purpose](features.md): outages, alarms and IAM policies
- [Run the server](server.md): keep your data, load test data
