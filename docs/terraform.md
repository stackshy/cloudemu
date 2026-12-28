# Terraform and OpenTofu

You can run your Terraform code against CloudEmu to see if it works before it costs anything. `init`, `apply`, `plan` and `destroy` are the real ones, with the real providers. OpenTofu works the same way.

## AWS, the easy way

Start the server:

```sh
cloudemu serve
```

In a checkout of the CloudEmu repository, put the `cloudemu-tf` script on your `PATH`:

```sh
ln -s "$PWD/contrib/terraform/cloudemu-tf" /usr/local/bin/cloudemu-tf
```

Then use it in place of `terraform`, in the directory with your `.tf` files:

```sh
cloudemu-tf init
cloudemu-tf apply
```

Your provider block can stay empty:

```hcl
provider "aws" {}
```

The script writes the endpoints into a file next to your code, `cloudemu_providers_override.tf`, and starts the real `tofu` or `terraform`. **Delete that file before you run plain `terraform` against real AWS**, and add it to `.gitignore`.

It expects CloudEmu on `http://localhost:4566`. If yours is somewhere else, set `CLOUDEMU_ENDPOINT`. The region is `us-east-1` unless you set `AWS_REGION`.

The script takes `tofu` if you have it and `terraform` if not. `CLOUDEMU_TF_BIN` names another program. It logs in as `test` / `test`, unless you set `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, or `AWS_PROFILE`.

## AWS, by hand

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
    iam      = "http://localhost:4566"
    sts      = "http://localhost:4566"
    # one line for every service you use
  }
}
```

A service you leave out goes to real AWS, so check the list.

With `skip_requesting_account_id` the provider does not know its account. A few resources need it, such as `aws_ecr_registry_scanning_configuration`, and fail with "Provider produced inconsistent result after apply". For those, remove the line and add `s3control = "http://localhost:4566"` to the endpoints. The provider then reads bucket tags from `000000000000.localhost`, so that name has to resolve on your machine.

## Google Cloud

Name the endpoint of each service you use, and give the provider any token:

```hcl
provider "google" {
  project      = "my-project"
  region       = "us-central1"
  access_token = "test"

  storage_custom_endpoint = "http://localhost:4569/storage/v1/"
  pubsub_custom_endpoint  = "http://localhost:4569/v1/"
  compute_custom_endpoint = "http://localhost:4569/compute/v1/"
}
```

The project has to exist, as in real GCP. The easiest way is to start CloudEmu with it:

```sh
cloudemu serve --project-id my-project
```

Terraform can also create it:

```hcl
provider "google" {
  access_token = "test"

  resource_manager_custom_endpoint = "http://localhost:4569/"
  service_usage_custom_endpoint    = "http://localhost:4569/"
  cloud_billing_custom_endpoint    = "http://localhost:4569/"
}

resource "google_project" "app" {
  project_id      = "my-app"
  name            = "My app"
  org_id          = "123456789012"
  deletion_policy = "DELETE"
}

resource "google_project_service" "pubsub" {
  project = google_project.app.project_id
  service = "pubsub.googleapis.com"
}
```

If you use GKE, Kafka, AlloyDB, Filestore or Memorystore, read [the part about shared paths](#google-cloud-services-that-share-a-path) as well.

## Azure

The `azurerm` provider asks one address for all the others, so you only set that one. The work is in the certificate: the provider always checks it, so you make one and give it to both sides.

```sh
openssl req -x509 -newkey rsa:2048 -nodes -keyout key.pem -out cert.pem -days 365 \
  -subj "/CN=cloudemu" \
  -addext "subjectAltName=IP:127.0.0.1,DNS:localhost" \
  -addext "basicConstraints=critical,CA:TRUE"

cloudemu serve --providers azure --tls-cert cert.pem --tls-key key.pem
```

In the terminal where you run Terraform:

```sh
export SSL_CERT_FILE=$PWD/cert.pem
export ARM_METADATA_HOSTNAME=127.0.0.1:4568
export ARM_SUBSCRIPTION_ID=00000000-0000-0000-0000-000000000000
export ARM_TENANT_ID=11111111-1111-1111-1111-111111111111
export ARM_CLIENT_ID=00000000-0000-0000-0000-000000000001
export ARM_CLIENT_SECRET=any
export ARM_RESOURCE_PROVIDER_REGISTRATIONS=none
```

```hcl
provider "azurerm" {
  features {}
}
```

On macOS, Go programs ignore `SSL_CERT_FILE`. Run Terraform in a Linux container there, or add the certificate to your keychain.

Two resources also call hosts outside Resource Manager:

- `azurerm_storage_account` calls `<account>.blob.core.windows.net` and its siblings. Turn that off with `features { storage { data_plane_available = false } }`.
- `azurerm_key_vault` waits for `https://<vault>.vault.azure.net/`. Run an HTTPS proxy that sends every connection to the Azure port, point `HTTPS_PROXY` at it, and add `*.vault.azure.net` to the names in the certificate.

### Azure CLI

`az` works with the same certificate. Give it a config directory of its own, so your real login stays as it is:

```sh
export AZURE_CONFIG_DIR=$PWD/az-cloudemu
export REQUESTS_CA_BUNDLE=$PWD/cert.pem

az config set core.instance_discovery=false   # don't ask Microsoft about this login host
az cloud register -n cloudemu --endpoint-resource-manager https://127.0.0.1:4568/
az cloud set -n cloudemu
az login --service-principal -u 00000000-0000-0000-0000-000000000001 -p any \
  --tenant 11111111-1111-1111-1111-111111111111

az group create -n demo -l eastus
```

## What we test

CI runs real OpenTofu against CloudEmu for AWS, Azure, Google Cloud, Kubernetes, OCI and Databricks. Each configuration is applied, changed, imported, saved and restored, and destroyed, and after each step a plan has to say "No changes". The configurations are in [contrib/terraform/fixtures](../contrib/terraform/fixtures), and they make good examples. [The README there](../contrib/terraform/README.md) lists the known limits and how to run the tests.

## Google Cloud services that share a path

On the internet, GKE and Managed Kafka have different hosts. On CloudEmu they share one port, and both use the path `/v1/projects/{p}/locations/{l}/clusters`. CloudEmu can usually tell which one you mean from the request. It can't when you list, and both have something in that location.

To be clear about it, put the real host name in front of the path:

```hcl
provider "google" {
  container_custom_endpoint     = "http://localhost:4569/container.googleapis.com/"
  managed_kafka_custom_endpoint = "http://localhost:4569/managedkafka.googleapis.com/v1/"
  filestore_custom_endpoint     = "http://localhost:4569/file.googleapis.com/v1/"
  redis_custom_endpoint         = "http://localhost:4569/redis.googleapis.com/v1/"
}
```

End it with the version, as the provider expects. GKE, Resource Manager, Service Usage and Cloud Billing are the exceptions: there the provider adds the version itself.

Go clients add the version too: `option.WithEndpoint("http://localhost:4569/managedkafka.googleapis.com")`. A request with the header `Host: managedkafka.googleapis.com` works as well.

These services share a path, so the host name decides:

- clusters (`locations/{l}/clusters`): `container`, `alloydb` and `managedkafka`
- instances (`locations/{l}/instances`): `file`, `redis`, `datafusion` and `securesourcemanager`
- repositories (`locations/{l}/repositories`): `securesourcemanager`, `artifactregistry` and `dataform`
- endpoints (`locations/{l}/endpoints`): `ids` and `us-central1-aiplatform` (with your region)
- backup plans (`locations/{l}/backupPlans`): `gkebackup` and `backupdr`
- instances of a project (`/v1/projects/{p}/instances`): `spanner` and `sqladmin`

Without the host name:

- A list of clusters goes to GKE, or to Kafka when GKE has none there. `alloydb_custom_endpoint = "http://localhost:4569/v1/"` is enough to create, change and delete AlloyDB clusters, but not to list them.
- A GKE and an AlloyDB cluster can't have the same name. The second one gets a 409.
- A Kafka and an AlloyDB cluster can. Calls for that name go to Kafka.
- `/v1/projects/{p}/instances` is Spanner when the project has a Spanner instance or the call has a `pageSize`, and Cloud SQL otherwise.
