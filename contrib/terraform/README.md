# Terraform against CloudEmu

There are two things in this directory: a small script that points your own Terraform at CloudEmu, and the tests that check that real Terraform works.

## Use it for your own code

Start the server with `cloudemu serve`. Then run `cloudemu-tf` in place of `terraform` or `tofu`:

```bash
/path/to/cloudemu/contrib/terraform/cloudemu-tf init
/path/to/cloudemu/contrib/terraform/cloudemu-tf apply
```

Your code needs only an empty `provider "aws" {}` block. The script writes the endpoints of all AWS services into `cloudemu_providers_override.tf` and starts the real program, so no call goes to AWS. Delete that file when you want to talk to the real AWS again.

It uses your `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, or your `AWS_PROFILE`, if you set them. That's what you need with `--enforce-auth`. Otherwise it logs in as `test` / `test`. No secret goes into the file.

The [Terraform page](../../docs/connect.md#terraform) shows how to write the provider block yourself, and how to use Azure and Google Cloud.

## Run the tests

Each directory in `fixtures/` is a small Terraform project. The tests create it, change it, import it, save and restore it, and destroy it. After each step Terraform has to say that nothing is left to change. If it finds a change, CloudEmu gave back something else than it was given.

You need `tofu` or `terraform`:

```bash
cd contrib/terraform
CLOUDEMU_TF_LEG=aws go test -count=1 -timeout 40m ./...     # or azure, gcp, k8s, oci
```

Without `CLOUDEMU_TF_LEG` all of them run, which takes long. `CLOUDEMU_TF_LEG=aws-serve` runs only against `cloudemu serve`, and `aws-inprocess` only inside the test. To test a binary or an image that you built, set `CLOUDEMU_BIN` or `CLOUDEMU_IMAGE`.

The Azure tests need Linux, because Go on macOS ignores `SSL_CERT_FILE`. On a Mac, build them with `GOOS=linux go test -c` and run them in a container with OpenTofu.

[Testing like a real user](../../docs/contributing/testing.md#terraform) explains every step.

## Known limits

An `aws_network_interface` with `security_groups` shows a change in every plan, because CloudEmu doesn't give the groups back. It does know them: a group that an interface uses can't be deleted, as on AWS.

## Add a test

Make a directory in `fixtures/` with a variable `tag_value`, and use it on at least one resource. Commit its `.terraform.lock.hcl`, so everybody gets the same provider. Then add a row to `lifecycleRows()`. A test reminds you if you forget.

Some arguments can't be read back from any cloud, such as `deletion_window_in_days` of a KMS key. After an import, Terraform wants to set them again. If your resource has one, add it to `importIgnore()`.
