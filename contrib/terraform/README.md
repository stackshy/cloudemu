# cloudemu terraform compatibility

Evidence that real **Terraform / OpenTofu** works against CloudEmu. This module
(its own Go module, so `terraform-exec` stays out of the core) drives the real
`tofu`/`terraform` binary against an **in-process** CloudEmu wire server and
against **`cloudemu serve`** (the binary, or the Docker image).

`TestTerraformLifecycle` runs each `fixtures/<case>/` through its whole
lifecycle: apply, plan, an in-place update, plan, `state rm` and import of
every resource, plan, snapshot and restore, a `--persist` restart, destroy, and
an import of each destroyed object (which must fail with "Cannot import
non-existent remote object"). The load-bearing assertion is that every plan
reports **no changes**. A change means a read did not round-trip what was
written (a "perpetual diff"). The steps and backends are described in
[docs/real-user-tests.md](../../docs/real-user-tests.md#terraform).

## Point your own Terraform at CloudEmu

The easy way is the `cloudemu-tf` wrapper in this directory. Run it in place of
`terraform`/`tofu`; your config needs only an empty `provider "aws" {}` block:

```bash
cloudemu serve &                                   # AWS on :4566
CLOUDEMU_ENDPOINT=http://localhost:4566 ./cloudemu-tf init
./cloudemu-tf apply
```

It writes `cloudemu_providers_override.tf` with an `endpoints {}` key for every
AWS service CloudEmu serves (the list is checked against `server/aws/aws.go` by
`wrapper_test.go`), so no call goes to real AWS. Two CloudEmu services have no
provider key and are not listed: Bedrock Agent Runtime and Savings Plans.

Credentials: if `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` are set (with
`AWS_SESSION_TOKEN` if needed), or `AWS_PROFILE` (with
`AWS_SHARED_CREDENTIALS_FILE` / `AWS_CONFIG_FILE`), the wrapper uses them as-is,
so it works against `cloudemu serve --enforce-auth`. No secret is written to the
override file. With none of them set it uses `test` / `test`. The override file
is created owner-only (0600) and is safe to delete.

To write the provider block by hand, use:

```hcl
provider "aws" {
  access_key = "test"
  secret_key = "test"
  region     = "us-east-1"

  s3_use_path_style           = true   # CloudEmu S3 is path-style
  skip_credentials_validation = true
  skip_metadata_api_check     = true

  endpoints {
    s3       = "http://localhost:4566"
    dynamodb = "http://localhost:4566"
    iam      = "http://localhost:4566"
    sts      = "http://localhost:4566"
    # ... one line per service you use
  }
}
```

Leave `skip_requesting_account_id` off. The provider then gets the account from
STS `GetCallerIdentity`, which CloudEmu serves (`000000000000` by default). With
the flag on, ARNs the provider builds itself (for example the Redshift cluster
ARN it tags by) get an empty account. Keep the `sts` endpoint set.

## Run the suite

```bash
cd contrib/terraform
go test -count=1 ./...                         # every leg; needs `tofu` (preferred) or `terraform`
CLOUDEMU_TF_LEG=aws go test -count=1 ./...     # one leg: aws, azure, gcp, k8s or oci
CLOUDEMU_TF_LEG=aws-serve go test -count=1 ./...  # one backend of a leg (inprocess or serve), as CI splits aws
CLOUDEMU_BIN=/path/to/cloudemu go test ./...   # serve rows on a binary you built
CLOUDEMU_IMAGE=cloudemu:local go test ./...    # serve rows on the Docker image
```

The azure leg needs Linux: azurerm trusts the Azure listener's certificate
through `SSL_CERT_FILE`, which Go ignores on macOS, so the leg skips there. On
a Mac, run the test binary in a Linux container (for example
`GOOS=linux go test -c` and the `ghcr.io/opentofu/opentofu` image).

The test prefers OpenTofu (MPL-2.0) and falls back to Terraform; the HCL is
identical on both. It skips when neither binary is installed, and fails
instead when `CLOUDEMU_REQUIRE_TOOLS` lists `tofu` (the CI legs). Each fixture
commits its `.terraform.lock.hcl`, so every run uses the same provider
versions; `init` is the only step that may reach the internet, to download
them. A new fixture is a directory under `fixtures/` with a `tag_value`
variable used on at least one resource, and a row in `lifecycleRows()`;
`TestGuardEveryFixtureRuns` fails until it has one.

The `import` step allows one kind of change: an argument the provider never
reads back from the API (for example `deletion_window_in_days` on
`aws_kms_key`). Real Terraform shows the same change after an import on the
real cloud. Those arguments are listed per resource type in `importIgnore()`,
taken from the provider's own `ImportStateVerifyIgnore` lists; the step applies
them and then wants an empty plan.

## Verified vs. known limits

A green suite proves only what its fixtures exercise. What each fixture asserts
is idempotent is verified; everything else is a known gap, closed as a fixture
needs it:

- **DynamoDB** — `PAY_PER_REQUEST` and `PROVISIONED` (with `read/write_capacity`)
  and `global_secondary_index` blocks round-trip.
- **Networking** — `aws_vpc`, `aws_subnet`, `aws_security_group`,
  `aws_route_table` and `aws_route_table_association` round-trip. A new security
  group is seeded with the real allow-all egress default (AWS only — Azure/GCP/OCI
  network groups keep their own defaults); `Revoke*` is idempotent (Terraform
  strips IPv4 and IPv6 defaults, and a v4-only VPC has no IPv6 one). ENIs don't
  yet model security-group membership, so `DeleteSecurityGroup` has no in-use
  dependency check — fine until instances/ENIs enter a fixture.
- **Lambda layers** — `aws_lambda_layer_version` and an `aws_lambda_function`
  that imports it round-trip. The row skips the import step: the provider cannot
  read back `filename`, and a changed `filename` replaces the layer version.
- **S3** — the base `aws_s3_bucket` round-trips. The standalone config resources
  (`aws_s3_bucket_policy`, `_public_access_block`, `_cors_configuration`,
  `_server_side_encryption_configuration`, `_lifecycle_configuration`) are **not**
  persisted — their writes are accepted as a no-op, so a config-resource fixture
  would drift. `GetBucketLocation` always reports `us-east-1`.
- **Persist/restore** — every AWS fixture survives an admin snapshot, reset
  and restore, and a `--persist` restart, with no plan changes.
