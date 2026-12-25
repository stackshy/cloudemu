# cloudemu

A local emulator for AWS, Azure, GCP and Kubernetes. Point the AWS SDK, the cloud CLIs or Terraform at it and run your tests without a cloud account.

```sh
npm install --save-dev cloudemu
npx cloudemu start
```

`start` runs the emulator in the background and returns when it is ready. `npx cloudemu stop` ends it.

On Windows, run `npx cloudemu serve` in a second terminal instead and stop it with Ctrl-C. The commands that manage the background process (`start`, `stop`, `status`, `logs`, `snapshot`) need Linux or macOS.

## With the AWS SDK

```js
import { CreateBucketCommand, ListBucketsCommand, S3Client } from "@aws-sdk/client-s3";

const s3 = new S3Client({
  endpoint: "http://127.0.0.1:4566",
  forcePathStyle: true,
  region: "us-east-1",
  credentials: { accessKeyId: "test", secretAccessKey: "test" },
});

await s3.send(new CreateBucketCommand({ Bucket: "photos" }));
console.log((await s3.send(new ListBucketsCommand({}))).Buckets);
```

## Around your tests

On Linux and macOS, npm can start it before the tests:

```json
{
  "scripts": {
    "pretest": "cloudemu start",
    "test": "vitest run",
    "posttest": "cloudemu stop"
  }
}
```

npm skips `posttest` when a test fails. The emulator then keeps running until `npx cloudemu stop`.

## Endpoints

| Cloud | Endpoint |
|---|---|
| AWS | `http://127.0.0.1:4566` |
| Azure | `https://127.0.0.1:4568` (self-signed certificate) |
| GCP | `http://127.0.0.1:4569` |
| Kubernetes | `https://127.0.0.1:4570` |

OCI is off by default. `npx cloudemu start --providers aws,azure,gcp,oci` adds it on port 4571.

The package contains the cloudemu binary of the same version and runs no install scripts. There are builds for Linux, macOS and Windows, on x64 and arm64.

- Docs: https://cloudemu.info
- Source and issues: https://github.com/stackshy/cloudemu
