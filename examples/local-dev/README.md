# Your app on CloudEmu

These small apps talk to AWS with the normal SDK. Each one makes an S3 bucket, writes and reads an object, and sends a message through SQS. To run them on your laptop, you change environment variables and no code.

## Run it

This starts CloudEmu and the Python app in Docker:

```sh
docker compose up --build
```

To run an app on your machine, keep CloudEmu running (`docker compose up cloudemu`, or `cloudemu serve`) and load the local settings:

```sh
set -a; . ./local.env.example; set +a

pip install -r python/requirements.txt && python python/app.py

(cd node && npm install && node app.mjs)

(cd terraform && terraform init && terraform apply)
```

## How it works

The AWS SDK reads its address from `AWS_ENDPOINT_URL`. On your machine, that's CloudEmu:

```sh
AWS_ENDPOINT_URL=http://127.0.0.1:4566   # inside compose: http://cloudemu:4566
AWS_ACCESS_KEY_ID=test
AWS_SECRET_ACCESS_KEY=test
AWS_REGION=us-east-1
AWS_DEFAULT_REGION=us-east-1   # the one Python reads
```

In production you leave `AWS_ENDPOINT_URL` out and use your real credentials or an IAM role. The two files `local.env.example` and `production.env.example` show both.

## If you copy this into your own app

**S3 in Go and Node.** With `http://127.0.0.1:4566` it just works. With a name such as `localhost` or `cloudemu`, these SDKs look for a host called `<bucket>.localhost`. Turn on path-style addressing, as the Node app does when `AWS_ENDPOINT_URL` is set. Python does it by itself.

**SQS.** Use a queue URL with a client for the region the queue is in. The Node app sets `useQueueUrlAsEndpoint: false`, which only CloudEmu 2.15.1 and older need.

**Terraform.** The three `skip_*` settings in `terraform/main.tf` are only for CloudEmu. Take them out for production.

**Your code stays as it is.** Run the server next to your app. You don't need to mock the SDK, import the CloudEmu Go module or write a `_test.go` file for this.

## The other clouds

- Azure: port 4568, HTTPS with a self-signed certificate
- GCP: port 4569, HTTP
- Kubernetes: port 4570, HTTPS
- OCI: port 4571, HTTP, only with `--providers aws,azure,gcp,oci`
