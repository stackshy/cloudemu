# Auth and IAM

Normally CloudEmu doesn't care who you are. Any credentials work, even `test` / `test`.

That's handy until you want to know whether your IAM policy is right. Then start the server with `--enforce-auth`:

```bash
cloudemu serve --enforce-auth --admin-token devtoken
```

Now every request needs valid credentials, and on AWS your policies decide what it may do.

| | Who are you? | What may you do? |
|---|---|---|
| AWS | checked | checked against IAM policies |
| Azure | checked | not checked |
| GCP | checked | not checked |
| OCI | checked | not checked |
| Kubernetes | checked | not checked |

This is for testing. Don't use it to protect a server that others can reach.

## AWS: try a policy

You need an access key, but you can't create one without having one. The admin token gets you out of that. Use it to add the first user:

```bash
curl -X POST http://localhost:4566/_cloudemu/seed \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d '{"iamUsers":[{"name":"admin","accessKeys":[{"accessKeyId":"AKIAADMIN00000000001","secretAccessKey":"adminsecret"}]}]}'
```

(An access key ID is `AKIA` and 16 capital letters or digits.)

From here on it's the normal AWS CLI. The admin creates Bob, and Bob may only list buckets:

```bash
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAADMIN00000000001 AWS_SECRET_ACCESS_KEY=adminsecret

aws s3 mb s3://photos
aws iam create-user --user-name bob
aws iam create-access-key --user-name bob
aws iam put-user-policy --user-name bob --policy-name list-buckets --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}'
```

Switch to Bob's key and see what happens:

```console
$ aws s3 ls
2026-12-28 10:36:18 photos

$ aws s3 ls s3://photos
An error occurred (AccessDenied) when calling the ListObjectsV2 operation: User: arn:aws:iam::000000000000:user/bob is not authorized to perform: s3:ListBucket on resource: arn:aws:s3:::photos because no identity-based policy allows the s3:ListBucket action
```

One difference to know: **a user without any policy may do everything here.** That's why the admin above needs none. The real AWS would deny everything.

Keys from `AssumeRole` work too, and the trust policy of the role decides who gets them.

## GCP: get a service account key

Create the account and its key with the admin token:

```bash
curl -X POST http://localhost:4569/v1/projects/cloudemu-local/serviceAccounts \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d '{"accountId":"app"}'

curl -X POST http://localhost:4569/v1/projects/cloudemu-local/serviceAccounts/app@cloudemu-local.iam.gserviceaccount.com/keys \
  -H "Authorization: Bearer devtoken" | jq -r .privateKeyData | base64 -d > key.json

export GOOGLE_APPLICATION_CREDENTIALS=$PWD/key.json
```

The key file points at CloudEmu, not at Google. So Google SDKs, `gcloud auth activate-service-account` and the Terraform provider log in with it as they always do.

The project must exist. `cloudemu-local` always does, and `--gcp-project` adds others.

## Azure: nothing to do

`az login` with a service principal and the `azurerm` Terraform provider get their tokens from CloudEmu and keep working. A token must have the right audience, must not be expired and must name a principal. CloudEmu can't check its signature, because only Microsoft has that key.

## OCI: add an API key

Create a user and upload the public half of your key with the admin token:

```bash
curl -X POST http://localhost:4571/20160918/users -H "Authorization: Bearer devtoken" \
  -H "Content-Type: application/json" \
  -d '{"compartmentId":"ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy","name":"admin","description":"signs OCI calls"}'

curl -X POST http://localhost:4571/20160918/users/<user OCID>/apiKeys -H "Authorization: Bearer devtoken" \
  -H "Content-Type: application/json" -d "{\"key\": $(jq -Rs . < oci_api_key_public.pem)}"
```

Put the tenancy, the user OCID, the `fingerprint` from the answer and your private key into the OCI config file. The SDKs and the CLI sign with it. (OCI runs only if you start it, with `--providers aws,azure,gcp,oci`.)

## Kubernetes

Use the kubeconfig that the cloud gives you, as usual. Each kind of cluster takes the token its cloud hands out:

| Cluster | Token |
|---|---|
| EKS | what `aws eks get-token` prints, valid for 15 minutes |
| GKE | a Google access token, as `gke-gcloud-auth-plugin` gets one |
| AKS | the one in the kubeconfig of `az aks get-credentials` |
| ARO, ROSA | the one in the admin kubeconfig, or one from the cluster's OAuth server |

The real ARO and ROSA put a client certificate into the admin kubeconfig. CloudEmu uses a token there.

## The admin token

It opens everything under `/_cloudemu`, where you reset, seed and take snapshots. Only `health` works without it. GCP, OCI and Kubernetes also take it as a bearer token, as you saw above.

If you don't choose one with `--admin-token` or `CLOUDEMU_ADMIN_TOKEN`, CloudEmu makes one up and prints it at the start. With `cloudemu start --enforce-auth` it goes into a file in `~/.cloudemu`, and commands such as `cloudemu snapshot` find it there.

---

The rest of this page is for looking things up.

## AWS in detail

Requests need a valid SigV4 signature and a clock that is at most 5 minutes off. The errors are 403, or 400 for services that speak the AWS JSON protocol, such as DynamoDB, SQS and KMS.

How closely a policy is checked depends on the service:

| Services | Checked |
|---|---|
| query and JSON services (EC2, IAM, SQS, DynamoDB, KMS, ...) | the operation |
| S3, Lambda, Route 53, CloudFront, and calls to API Gateway REST methods with `AWS_IAM` | the operation and the resource. For Lambda also the policy of the function |
| other REST services, such as EKS | the whole service. Only a grant like `eks:*` passes |

An `AssumeRoleWithWebIdentity` or `AssumeRoleWithSAML` call must not be signed, so a signed one is refused.

## GCP in detail

CloudEmu accepts an access token from its own `/token` endpoint or from `generateAccessToken`, a JWT that a service account signed itself, and the admin token. Anything else gets a 401.

The `/token` endpoint works without `--enforce-auth` as well. It takes service account keys (the `jwt-bearer` grant) and answers `invalid_grant` for a bad signature, an assertion older than an hour, a disabled key or a deleted account. Deleting or disabling an account stops its tokens at once.

`signBlob` and `signJwt` sign with a key that Google would manage for the account. It shows up in `keys.list` as `SYSTEM_MANAGED` and you can't delete it. `signJwt` doesn't add an `exp` for you.

To check a signature, get the public keys of an account. You don't need a token for these:

```bash
curl http://localhost:4569/service_accounts/v1/jwk/app@cloudemu-local.iam.gserviceaccount.com           # JSON Web Key Set
curl http://localhost:4569/service_accounts/v1/metadata/x509/app@cloudemu-local.iam.gserviceaccount.com  # X.509 certificates
curl http://localhost:4569/service_accounts/v1/metadata/raw/app@cloudemu-local.iam.gserviceaccount.com   # modulus and exponent
```

What isn't there: API keys (`?key=`), public objects (`allUsers`), user credentials, workload identity federation and ID tokens. A signed URL for Cloud Storage isn't verified, so with `--enforce-auth` it needs a token too. The gRPC port for Bigtable doesn't check anyone, because clients with `*_EMULATOR_HOST` don't send a token.

## Azure in detail

The audience of a token can be Resource Manager, Graph, a data-plane host such as `https://storage.azure.com`, or CloudEmu's own address. The token endpoint sets it from the `scope` or `resource` you ask for.

Only the client credentials flow exists. Device code, authorize and logout answer `invalid_request`. The metadata, OpenID and token endpoints are open to everybody.

## OCI in detail

The signature must cover the request target, the host and the date, and for a request with a body also its hash, type and length. (`PutObject` and `UploadPart` don't sign the body.) The date may be 5 minutes off. A failure is a `401 NotAuthenticated`.

Pre-authenticated request URLs need no signature. A bucket with public access `ObjectRead` can be read and listed by anyone, and one with `ObjectReadWithoutList` can be read. Any other bucket answers an unsigned read with 404.

When you delete a key or its user, the key stops working at once. Instance, resource and security-token principals don't exist here.

## Kubernetes in detail

A wrong token gets a 401. No token gets a 401 on EKS from version 1.32 on, and a 403 for `system:anonymous` everywhere else. `/healthz`, `/livez` and `/readyz` are always open.

AKS doesn't take Entra ID tokens from `kubelogin`. The OAuth server of ARO and ROSA lets any user name and password in.

If you build a server in Go with `K8sAPI` and `EnforceAuth`, it knows only the tokens of its own cloud. To share the clusters between clouds, create one server with `server/kubernetes.NewServer` and set it as `K8sServer` in the `Drivers` of each.

## Stages per cloud

A request passes the same checks in the same order in every cloud ([request pipeline](architecture-details.md#request-pipeline)). `--enforce-auth` turns on only the first and the fourth. The rest is always on.

| Stage | AWS | Azure | GCP | OCI | Kubernetes |
|---|---|---|---|---|---|
| Authenticate | SigV4 | token claims | access token | request signature | cluster token |
| Admit | | api-version of Resource Manager and Key Vault | | | |
| Scope | region | subscription, resource group | project | compartment of a list | |
| Authorize | IAM policies | | | | |
| Containers | | provider registration, resource group | project exists | | |
| Locks | | management locks | | | |
| Audit | CloudTrail | Activity Log | Cloud Audit Logs | | |

CloudTrail has the calls that a service answered, failed ones included, and the ones IAM denied. The Activity Log has writes, deletes and actions, also when a lock or a missing resource group stopped them. A request with bad credentials isn't recorded anywhere.

If you call something that CloudEmu doesn't have, you still need valid credentials to be told so.
