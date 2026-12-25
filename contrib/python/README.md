# cloudemu

A local emulator for AWS, Azure, GCP and Kubernetes. Point boto3, the cloud CLIs or Terraform at it and run your tests without a cloud account.

```sh
pip install cloudemu
cloudemu start
```

`start` runs the emulator in the background and returns when it is ready. `cloudemu stop` ends it.

On Windows, run `cloudemu serve` in a second terminal instead and stop it with Ctrl-C. The commands that manage the background process (`start`, `stop`, `status`, `logs`, `snapshot`) need Linux or macOS.

## With boto3

```python
import boto3

s3 = boto3.client(
    "s3",
    endpoint_url="http://127.0.0.1:4566",
    region_name="us-east-1",
    aws_access_key_id="test",
    aws_secret_access_key="test",
)
s3.create_bucket(Bucket="photos")
print([b["Name"] for b in s3.list_buckets()["Buckets"]])
```

To leave your code as it is, set the endpoint in the shell instead. This also works for the AWS CLI, in bash and zsh:

```sh
eval "$(cloudemu env)"
```

## With pytest

This fixture is for Linux and macOS:

```python
# conftest.py
import subprocess

import pytest


@pytest.fixture(scope="session", autouse=True)
def cloud():
    subprocess.run(["cloudemu", "start"], check=True)
    yield
    subprocess.run(["cloudemu", "stop"], check=True)
```

## Endpoints

| Cloud | Endpoint |
|---|---|
| AWS | `http://127.0.0.1:4566` |
| Azure | `https://127.0.0.1:4568` (self-signed certificate) |
| GCP | `http://127.0.0.1:4569` |
| Kubernetes | `https://127.0.0.1:4570` |

OCI is off by default. `cloudemu start --providers aws,azure,gcp,oci` adds it on port 4571.

The package contains the cloudemu binary of the same version and has no Python dependencies. There are wheels for Linux, macOS and Windows, on x64 and arm64.

- Docs: https://cloudemu.info
- Source and issues: https://github.com/stackshy/cloudemu
