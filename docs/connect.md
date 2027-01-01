# Connect your code

Your app stays as it is. You only tell its cloud client a new address, and the calls go to your laptop.

```
   before    your app  --->  SDK client  --->  s3.us-east-1.amazonaws.com
   now       your app  --->  SDK client  --->  127.0.0.1:4566
```

Start CloudEmu first ([Getting started](getting-started.md)), then go to the part you need:
[AWS](#aws), [Google Cloud](#google-cloud), [Azure](#azure), [Oracle Cloud](#oracle-cloud), [Databricks](#databricks), [Terraform](#terraform), [Azure CLI](#azure-cli), [Kubernetes](#kubernetes) or [Go tests](#go-tests).

## AWS

Set these and start your app in the same terminal:

```sh
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_REGION=us-east-1 AWS_DEFAULT_REGION=us-east-1
```

An old SDK ignores `AWS_ENDPOINT_URL` without telling you, and talks to the real AWS. The Go SDK, for example, reads it since the end of 2023. If you aren't sure, set the address in code:

```go
client := s3.NewFromConfig(cfg, func(o *s3.Options) {
	o.BaseEndpoint = aws.String("http://127.0.0.1:4566")
	o.UsePathStyle = true
})
```

```python
s3 = boto3.client("s3", endpoint_url="http://127.0.0.1:4566",
                  aws_access_key_id="test", aws_secret_access_key="test",
                  region_name="us-east-1")
```

- `BaseEndpoint` or `endpoint_url` is the address of CloudEmu.
- `UsePathStyle` is only for S3. Without it, the SDK may look for a host called `my-bucket.localhost`, and your machine doesn't know that one.

Read the address from a variable of your own, such as `CLOUDEMU_ENDPOINT`, and set it only on your laptop. In production it's empty and your app talks to the real AWS.

## Google Cloud

```go
client, err := storage.NewClient(ctx,
	option.WithEndpoint("http://127.0.0.1:4569/storage/v1/"),
	option.WithoutAuthentication())
```

- `WithEndpoint` is the address. Only Cloud Storage needs `/storage/v1/` at the end. If you forget it, the client retries forever and your app seems to hang.
- `WithoutAuthentication` keeps the SDK from looking for real Google credentials.

A project has to exist before you use it, as in the real cloud. CloudEmu starts with `cloudemu-local`. For your own name, start it with `cloudemu serve --project-id my-project`.

## Azure

```go
opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
	Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
		cloud.ResourceManager: {
			Endpoint: "https://127.0.0.1:4568",
			Audience: "https://management.azure.com",
		},
	}},
}}
```

Give `opts` to every client you create.

- `Endpoint` is the address. Azure SDKs insist on HTTPS, so your app has to [trust the certificate](#the-azure-certificate).
- `Audience` stays as it is here.
- The credential can be any `azcore.TokenCredential`. Nobody checks the token.
- The subscription is `00000000-0000-0000-0000-000000000000`. To use your own, start CloudEmu with `--azure-subscription <id>`.

### The Azure certificate

CloudEmu makes a new certificate at every start. On your own machine it's fine to skip the check: `curl -k`, `NODE_TLS_REJECT_UNAUTHORIZED=0` in Node.js, `connection_verify=False` in the Python SDK, or `InsecureSkipVerify` in Go.

If you'd rather check it, `cloudemu serve --azure-cert-file azure.pem` writes it to a file that you can trust.

## Oracle Cloud

OCI is off at first, so name it when you start:

```sh
cloudemu serve --providers aws,azure,gcp,oci
```

Set the host of your OCI client to `http://127.0.0.1:4571`. The tenancy, which is also the root compartment, is `ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy`. Creating a bucket looks like this:

```sh
NS=$(curl -s http://127.0.0.1:4571/n | tr -d '"')
curl -X POST http://127.0.0.1:4571/n/$NS/b -H "Content-Type: application/json" \
  -d '{"name":"photos","compartmentId":"ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy"}'
```

`NS` is the Object Storage namespace. The first call asks for it.

## Databricks

Databricks lives on the Azure port. Set `Host` to `https://127.0.0.1:4568` and `Token` to anything.

## Terraform

`init`, `plan`, `apply` and `destroy` are the real ones, with the real providers. OpenTofu works the same way.

### Terraform on AWS

Name the address of every service you use:

```hcl
provider "aws" {
  region     = "us-east-1"
  access_key = "test"
  secret_key = "test"

  s3_use_path_style           = true
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    s3       = "http://localhost:4566"
    dynamodb = "http://localhost:4566"
  }
}
```

**A service you leave out goes to the real AWS.** If you don't want to keep that list, use the script [`cloudemu-tf`](../contrib/terraform/README.md) in place of `terraform`. It fills in all of them for you.

The three `skip_` lines keep the provider from asking the real AWS who you are.

### Terraform on Google Cloud

```hcl
provider "google" {
  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "test"

  storage_custom_endpoint = "http://localhost:4569/storage/v1/"
  pubsub_custom_endpoint  = "http://localhost:4569/v1/"
  compute_custom_endpoint = "http://localhost:4569/compute/v1/"
}
```

Every service has a `..._custom_endpoint`. Some services share a path on one port, such as GKE, AlloyDB and Kafka. For those, put the real host name in front:

```hcl
container_custom_endpoint     = "http://localhost:4569/container.googleapis.com/"
alloydb_custom_endpoint       = "http://localhost:4569/alloydb.googleapis.com/v1/"
managed_kafka_custom_endpoint = "http://localhost:4569/managedkafka.googleapis.com/v1/"
```

### Terraform on Azure

The provider always checks the certificate. Make one, and give it to both sides:

```sh
openssl req -x509 -newkey rsa:2048 -nodes -keyout key.pem -out cert.pem -days 365 -subj "/CN=cloudemu" \
  -addext "subjectAltName=IP:127.0.0.1,DNS:localhost" -addext "basicConstraints=critical,CA:TRUE"

cloudemu serve --tls-cert cert.pem --tls-key key.pem
```

Set these where you run Terraform. The provider block stays empty: `provider "azurerm" { features {} }`.

```sh
export SSL_CERT_FILE=$PWD/cert.pem                  # trust the certificate
export ARM_METADATA_HOSTNAME=127.0.0.1:4568         # the address of CloudEmu
export ARM_SUBSCRIPTION_ID=00000000-0000-0000-0000-000000000000
export ARM_TENANT_ID=11111111-1111-1111-1111-111111111111
export ARM_CLIENT_ID=00000000-0000-0000-0000-000000000001 ARM_CLIENT_SECRET=any
export ARM_RESOURCE_PROVIDER_REGISTRATIONS=none
```

macOS ignores `SSL_CERT_FILE`. Add the certificate to your keychain there, or run Terraform in a Linux container.

## Azure CLI

Use the certificate from above, and a config folder of its own, so your real login stays untouched:

```sh
export AZURE_CONFIG_DIR=$PWD/az-cloudemu REQUESTS_CA_BUNDLE=$PWD/cert.pem

az config set core.instance_discovery=false
az cloud register -n cloudemu --endpoint-resource-manager https://127.0.0.1:4568/
az cloud set -n cloudemu
az login --service-principal -u 00000000-0000-0000-0000-000000000001 -p any \
  --tenant 11111111-1111-1111-1111-111111111111

az group create -n demo -l eastus
```

## Kubernetes

Create a cluster in EKS, AKS or GKE and use it with `kubectl`, Helm or `client-go`:

```sh
aws eks create-cluster --name demo --role-arn arn:aws:iam::000000000000:role/eks \
  --resources-vpc-config subnetIds=<subnet A>,<subnet B>
aws eks update-kubeconfig --name demo

kubectl create deployment web --image=nginx --replicas=2
kubectl get pods
```

- `--role-arn` can name any role.
- `subnetIds` takes two subnets that exist, in two availability zones, as on AWS.

The pods say `Running`, but no container starts. [Services](services.md#kubernetes) says what that means for you.

## Go tests

In a Go test you can start CloudEmu inside the test. You need no server and no container:

```go
import (
	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func TestUpload(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	defer ts.Close()

	client := s3.New(s3.Options{
		Region:       "us-east-1",
		Credentials:  credentials.NewStaticCredentialsProvider("test", "test", ""),
		BaseEndpoint: aws.String(ts.URL),
		UsePathStyle: true,
	})
	// call your own code with this client
}
```

Every test gets a cloud of its own. Google Cloud works the same way with `gcpserver` and `cloudemu.NewGCP()`. Azure needs `httptest.NewTLSServer`, and `Transport: ts.Client()` in its options.
