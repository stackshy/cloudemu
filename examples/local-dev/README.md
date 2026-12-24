# Local development with cloudemu

These examples show how to point a normal application at cloudemu without changing the application code. cloudemu runs as a server, and the app's SDK is redirected to it with environment variables. The code path that runs locally is the same one that runs in production.

There are no `_test.go` files, no cloudemu imports and no mocked clients here. Each app is a plain AWS SDK program that creates an S3 bucket, writes and reads an object, and sends and receives an SQS message.

## Run it

Start cloudemu and the Python app in Docker:

```sh
docker compose up --build
```

To run the apps on your host, keep the server running (`docker compose up cloudemu`, or `cloudemu serve`) and load the local settings:

```sh
set -a; . ./local.env.example; set +a

pip install -r python/requirements.txt && python python/app.py

(cd node && npm install && node app.mjs)

(cd terraform && terraform init && terraform apply)
```

## The pattern

One configuration, two environments. The variable names are the same in both:

| Variable | Local (cloudemu) | Production |
| --- | --- | --- |
| `AWS_ENDPOINT_URL` | `http://127.0.0.1:4566` (`http://cloudemu:4566` inside compose) | unset |
| `AWS_ACCESS_KEY_ID` | `test` | real credentials or an IAM role |
| `AWS_SECRET_ACCESS_KEY` | `test` | real credentials or an IAM role |
| `AWS_REGION` | `us-east-1` | your region |

See `local.env.example` and `production.env.example`. Recent AWS SDKs and the Terraform AWS provider read `AWS_ENDPOINT_URL` themselves, so the application needs no cloudemu-specific code.

Notes from the examples:

- S3 addressing: with `http://127.0.0.1:4566` every SDK works as is. With a hostname (`localhost`, or `cloudemu` inside compose) the Go and JS SDKs default to `bucket.host` names that do not resolve, so the Node app switches to path-style when `AWS_ENDPOINT_URL` is set. boto3 uses path-style for custom endpoints on its own.
- Node: S3 uses `forcePathStyle` when an endpoint is set, because a local endpoint has no per-bucket DNS names. The SQS client sets `useQueueUrlAsEndpoint: false` because cloudemu v2.15.1 and earlier return queue URLs on the real AWS host. Later versions do not need it.
- SQS queue URLs: a cloudemu queue URL names no region, so use it with a client for the region the queue was created in.
- Terraform: the three `skip_*` settings in `terraform/main.tf` are only needed locally, since there is no real STS or metadata service. Remove them for production.

## Endpoints

| Cloud | Port | Protocol |
| --- | --- | --- |
| AWS | 4566 | HTTP |
| Azure | 4568 | HTTPS, self-signed certificate |
| GCP | 4569 | HTTP |
| Kubernetes | 4570 | HTTPS |
| OCI | 4571 | opt-in with `--providers aws,azure,gcp,oci` |

## Don't

- Don't write a `_test.go` file to integrate with cloudemu. Run the server and use your real code.
- Don't import the cloudemu Go module into the application. It is only for Go code that embeds cloudemu in-process (Go unit tests).
- Don't mock the SDK clients. Point them at the endpoint instead.
