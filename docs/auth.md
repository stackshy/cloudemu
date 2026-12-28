# Auth and IAM

Normally CloudEmu doesn't care who you are. Any credentials work, even `test` / `test`.

That's handy until you want to know whether your IAM policy is right. Then start the server with `--enforce-auth`:

```bash
cloudemu serve --enforce-auth --admin-token devtoken
```

Every request then needs valid credentials, and on AWS your policies decide what it may do.

Azure, GCP, OCI and Kubernetes check who you are, but not yet what you may do. A valid login there can do everything.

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

In a Go test you can ask about a policy without a server. A `Deny` beats an `Allow`, no match means no, and `*` and `?` work as wildcards:

```go
ok, err := aws.IAM.CheckPermission(ctx, "bob", "s3:DeleteObject", "arn:aws:s3:::photos/cat.jpg")
```

## GCP: get a service account key

Create the account and its key with the admin token:

```bash
curl -X POST http://localhost:4569/v1/projects/cloudemu-local/serviceAccounts \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d '{"accountId":"my-app"}'

curl -X POST http://localhost:4569/v1/projects/cloudemu-local/serviceAccounts/my-app@cloudemu-local.iam.gserviceaccount.com/keys \
  -H "Authorization: Bearer devtoken" | jq -r .privateKeyData | base64 -d > key.json

export GOOGLE_APPLICATION_CREDENTIALS=$PWD/key.json
```

The key file points at CloudEmu, not at Google. So Google SDKs, `gcloud auth activate-service-account` and the Terraform provider log in with it as they always do.

The project must exist. `cloudemu-local` always does, and `--gcp-project` adds others.

## Azure: nothing to do

`az login` with a service principal and the `azurerm` Terraform provider get their tokens from CloudEmu and keep working. A token must have the right audience, must not be expired and must name a principal. CloudEmu can't check its signature, because only Microsoft has that key.

Keys work too. Blob, Queue and Table Storage take the account keys and the SAS tokens you sign with them. Cosmos DB takes its master keys and Event Grid its access keys. The container registry swaps your Entra token for its own, as the SDK does by itself.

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

You can also put the user and its public key into a [seed file](server.md#load-test-data). You pick the user OCID there, so you can write the OCI config file before the server starts:

```json
{ "ociUsers": [{ "id": "ocid1.user.oc1..aaaaaaaaexample", "name": "admin",
    "apiKeys": ["-----BEGIN PUBLIC KEY-----\n...\n-----END PUBLIC KEY-----"] }] }
```

## Kubernetes

Use the kubeconfig that the cloud gives you, as usual. Each kind of cluster takes the token its cloud hands out:

- EKS takes what `aws eks get-token` prints. It's valid for 15 minutes.
- GKE takes a Google access token, the kind `gke-gcloud-auth-plugin` gets for you.
- AKS takes the one in the kubeconfig of `az aks get-credentials --admin`, unless you set `disableLocalAccounts`. A cluster with Microsoft Entra integration (`aadProfile`) also takes the Entra token that `kubelogin` gets.
- ARO and ROSA take the one in the admin kubeconfig, or one from the OAuth server of the cluster.

The real ARO and ROSA put a client certificate into the admin kubeconfig. CloudEmu uses a token there.

## The admin token

It opens everything under `/_cloudemu`, where you reset, seed and take snapshots. Only `health` works without it. GCP, OCI and Kubernetes also take it as a bearer token, as you saw above.

If you don't choose one with `--admin-token` or `CLOUDEMU_ADMIN_TOKEN`, CloudEmu makes one up and prints it at the start. With `cloudemu start --enforce-auth` it goes into a file in `~/.cloudemu`, and commands such as `cloudemu snapshot` find it there.

---

The rest of this page is for looking things up.

## AWS in detail

Requests need a valid SigV4 signature and a clock that is at most 5 minutes off. The errors are 403, or 400 for services that speak the AWS JSON protocol, such as DynamoDB, SQS and KMS.

How closely a policy is checked depends on the service.

Services that speak the AWS query or JSON protocol, such as EC2, IAM, SQS, DynamoDB and KMS, check the operation: may you call `iam:CreateUser`? A denied EC2 call answers `UnauthorizedOperation`, the others `AccessDenied`.

S3, Lambda, Route 53 and CloudFront also check the resource, so a policy for one bucket or one function works. Calls to an API Gateway REST method with `AWS_IAM` do too, and need `execute-api:Invoke`.

The other REST services, such as EKS, are checked as a whole. You need a grant like `eks:*` on `*`. **A finer policy on one of them is denied**, and a `Deny` that touches the service denies every call to it.

A few things behave in a way you may not expect:

- **S3.** Bucket policies aren't evaluated. A copy also needs `s3:GetObject` on the source. If you delete many objects at once and may not delete one of them, the whole request is denied. The real S3 deletes the others. A bucket name in the host works for `<bucket>.s3.localhost`, `<bucket>.s3.localhost.localstack.cloud` and the names AWS uses. A presigned URL may live 7 days at most.
- **Lambda.** The policy of the function counts too: it can let a user or a role session invoke it. A function URL without auth answers only if that policy allows everybody, as `aws lambda add-permission --principal '*'` does. Creating a function with tags needs `lambda:TagResource`, and with layers `lambda:GetLayerVersion`.
- **Route 53 and CloudFront.** Making a private zone also needs `ec2:DescribeVpcs`. `CreateDistributionWithTags` also needs `cloudfront:TagResource` on `distribution/*`.
- **Roles.** The trust policy decides who may assume a role, with conditions such as `sts:ExternalId`. If it names the whole account, the caller needs a policy that allows `sts:AssumeRole` as well. Session tags need `sts:TagSession`, and a source identity needs `sts:SetSourceIdentity`. If you delete a user and create another with the same name, the new one isn't trusted.
- **Temporary credentials.** Those from `GetFederationToken` and `GetSessionToken` can't call IAM. In STS, both can call `GetCallerIdentity`, and a session token also `AssumeRole`. A role session can't ask for either kind.
- **The account root** may do everything, like a user without a policy. A role session always needs its policies.

Calls that AWS serves without credentials, such as a Cognito sign-in, need none here either. The policies of an API Gateway API are not evaluated.

An `AssumeRoleWithWebIdentity` or `AssumeRoleWithSAML` call must not be signed, so a signed one is refused.

## GCP in detail

CloudEmu accepts an access token from its own `/token` endpoint or from `generateAccessToken`, a JWT that a service account signed itself, and the admin token. Anything else gets a 401.

The `/token` endpoint works without `--enforce-auth` as well. It takes service account keys (the `jwt-bearer` grant) and answers `invalid_grant` for a bad signature, an assertion older than an hour, a disabled key or a deleted account. Deleting or disabling an account stops its tokens at once.

`signBlob` and `signJwt` sign with a key that Google would manage for the account. It shows up in `keys.list` as `SYSTEM_MANAGED` and you can't delete it. `signJwt` doesn't add an `exp` for you.

To check a signature, get the public keys of an account. You don't need a token for these:

```bash
curl http://localhost:4569/service_accounts/v1/jwk/my-app@cloudemu-local.iam.gserviceaccount.com           # JSON Web Key Set
curl http://localhost:4569/service_accounts/v1/metadata/x509/my-app@cloudemu-local.iam.gserviceaccount.com  # X.509 certificates
curl http://localhost:4569/service_accounts/v1/metadata/raw/my-app@cloudemu-local.iam.gserviceaccount.com   # modulus and exponent
```

What isn't there: API keys (`?key=`), public objects (`allUsers`), user credentials, workload identity federation and ID tokens. A signed URL for Cloud Storage isn't verified, so with `--enforce-auth` it needs a token too. The gRPC port for Bigtable takes the same tokens as the REST port. Clients that use `BIGTABLE_EMULATOR_HOST` send none, so give them one yourself or run a server without `--enforce-auth`.

## Azure in detail

The audience of a token can be Resource Manager, Graph, a data-plane host such as `https://storage.azure.com`, or CloudEmu's own address. The token endpoint sets it from the `scope` or `resource` you ask for. Storage, Key Vault, Cosmos DB, Event Grid and the container registry refuse a token for another service. The registry also takes one for Resource Manager.

A wrong account key or a changed SAS token gets a 403 `AuthenticationFailed`, and so does a request signed more than 15 minutes ago. Anyone can read a container with public access. In any other container a read without credentials answers 401, or 404 if it names no `x-ms-version` or one before 2019-12-12. A SAS token needs an expiry time, and only the account key or an Entra token reads or sets an access policy. To copy a blob you also need access to the source: the key of the same account, an Entra token, a SAS token in the source URL, or a public container. If you turn off shared key access or public access for the account, its keys or the public reads stop working.

What isn't there: SAS tokens for Service Bus and Event Hubs, the `api-key` of AI Search and Azure OpenAI, user delegation SAS tokens, Cosmos DB resource tokens, and the admin user of a container registry. Use an Entra token there.

Only the client credentials flow exists. Device code, authorize and logout answer `invalid_request`. The metadata, OpenID and token endpoints are open to everybody.

## OCI in detail

The signature must cover the request target, the host and the date, and for a request with a body also its hash, type and length. (`PutObject` and `UploadPart` don't sign the body.) The date may be 5 minutes off. A failure is a `401 NotAuthenticated`.

Pre-authenticated request URLs need no signature. A bucket with public access `ObjectRead` can be read and listed by anyone, and one with `ObjectReadWithoutList` can be read. Any other bucket answers an unsigned read with 404.

When you delete a key or its user, the key stops working at once. Instance, resource and security-token principals don't exist here.

## Kubernetes in detail

A wrong token gets a 401. No token gets a 401 on EKS from version 1.32 on, and a 403 for `system:anonymous` everywhere else. `/healthz`, `/livez` and `/readyz` are always open.

### Logging in to OpenShift

ARO and ROSA clusters check passwords, even without `--enforce-auth`.

On ARO, `oc login -u kubeadmin` takes the password that `az aro list-credentials` prints. Delete the Secret `kubeadmin` in `kube-system` and that user is gone.

On ROSA, add users with `rosa create idp --type htpasswd`. On both, you can also put an htpasswd file with bcrypt lines into a Secret in `openshift-config` and name it in the `OAuth` object `cluster`, as on a real cluster. Other identity providers, such as GitHub or LDAP, are stored, but nobody can log in with them.

If you build a server in Go with `K8sAPI` and `EnforceAuth`, it knows only the tokens of its own cloud. To share the clusters between clouds, create one server with `server/kubernetes.NewServer` and set it as `K8sServer` in the `Drivers` of each.

## ROSA in detail

The API of the OpenShift Cluster Manager takes the admin token or an access token from its own token endpoint. To get one, seed an offline token and trade it in:

```bash
curl -X POST http://localhost:4566/_cloudemu/seed \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" -d '{"ocmOfflineTokens":["my-offline-token"]}'
curl -X POST http://localhost:4566/auth/realms/redhat-external/protocol/openid-connect/token \
  -d grant_type=refresh_token -d client_id=cloud-services -d refresh_token=my-offline-token
```

The access token is valid for 15 minutes. A service account sends the seeded token as its `client_secret`. `rosa login --token` expects a JWT, so seed one that looks like a JWT with `"typ":"Offline"`.

## Stages per cloud

A request passes the same checks in the same order in every cloud ([request pipeline](architecture-details.md#request-pipeline)). The first and the fourth need `--enforce-auth`. The rest is always on:

1. **Who is calling?** With `--enforce-auth`, CloudEmu checks the signature or the token.
2. **Is the request well formed?** Resource Manager and Key Vault on Azure want an `api-version`.
3. **Where does it belong?** That's the region on AWS, the subscription and resource group on Azure, the project on GCP and the compartment on OCI.
4. **Is it allowed?** With `--enforce-auth`, AWS checks the IAM policies.
5. **Does that place exist?** Azure wants the resource group to exist and the provider to be registered. GCP wants the project to exist.
6. **Is it locked?** Azure has management locks.

After that, AWS writes the call to CloudTrail, Azure to the Activity Log and GCP to the Cloud Audit Logs.

CloudTrail has the calls that a service answered, failed ones included, and the ones IAM denied. The Activity Log has writes, deletes and actions, also when a lock or a missing resource group stopped them. A request with bad credentials isn't recorded anywhere.

If you call something that CloudEmu doesn't have, you still need valid credentials to be told so.
