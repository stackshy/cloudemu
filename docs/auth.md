# Auth and IAM

By default cloudemu accepts any credentials, so SDKs work with dummy values such as `test` / `test`. Start the server with `--enforce-auth` to authenticate requests and authorize AWS calls against IAM policies.

```bash
cloudemu serve --enforce-auth --admin-token devtoken
```

## Seeding the first access key

Under `--enforce-auth` there is no unsigned way to create the first IAM access key. Seed one with the admin token (printed once at startup if you don't set `--admin-token`):

```bash
curl -X POST http://localhost:4566/_cloudemu/seed \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d '{"iamUsers":[{"name":"admin","accessKeys":[{"accessKeyId":"AKIAADMIN00000000001","secretAccessKey":"adminsecret"}]}]}'
```

Access key IDs must be `AKIA` followed by 16 uppercase letters or digits. Then use that key with the AWS CLI or SDKs to create users, policies and keys as usual.

## What is checked

| Cloud | Authentication | Authorization |
|---|---|---|
| AWS | SigV4 signature from a registered IAM access key or an STS temporary (`ASIA`) credential. Unknown or expired sessions are rejected, as are requests outside a 5-minute clock skew. Returns `403`, or `400` from services that speak the AWS JSON protocol, such as DynamoDB, SQS and KMS. A denied permission has the same status. | IAM policies, explicit deny overriding allow. Per operation for query and JSON-RPC services; per resource for S3 (bucket and object ARNs), Lambda (including resource-based policies and function URLs), Route 53, CloudFront and invokes of API Gateway REST methods with `AWS_IAM`; service level for other REST services. |
| Azure | `Authorization: Bearer` token with an accepted audience, unexpired `exp` and a principal claim. Returns `401`. | Not enforced (no RBAC). |
| GCP | `Authorization: Bearer` token: an access token from the emulator's `/token` endpoint or `generateAccessToken`, a self-signed service-account JWT, or the admin token. Returns `401` with Google's `UNAUTHENTICATED` body. | Not enforced yet (no IAM role checks). |
| OCI | An OCI request signature (`Authorization: Signature ...`, RSA-SHA256) made with an API key a user holds, covering the request target, host and date; a POST, PUT or PATCH also covers `x-content-sha256`, `content-type` and `content-length`, except Object Storage PutObject and UploadPart. The body must match its signed hash and the date must be within 5 minutes. The admin token is also accepted as a bearer token. Returns `401` `NotAuthenticated`. Pre-authenticated request URLs (`/p/...`) need no signature. A bucket with `publicAccessType` `ObjectRead` serves GetObject, HeadObject and ListObjects without credentials, and `ObjectReadWithoutList` the first two; an unsigned read of any other bucket answers `404` `BucketNotFound` as if it did not exist. | Not enforced. |
| Kubernetes | `Authorization: Bearer` with the token in the kubeconfig the cloud issued for that cluster, a token the cluster's OpenShift OAuth server minted, an `aws eks get-token` token signed by an IAM key or STS session (EKS), a GCP access token from the emulator (GKE), or the admin token. A wrong token gets `401`. A request with no token gets `401` on EKS from Kubernetes 1.32 on, and `403` (`system:anonymous`) elsewhere, where `/version` stays open. For a cluster that does not exist it gets `401`, and `404` with a token. `/healthz`, `/livez` and `/readyz` are open on every cluster. | Not enforced (no RBAC). |
| OpenShift Cluster Manager (ROSA, on the AWS port) | `Authorization: Bearer` with an access token of the token endpoint (15 minutes), or the admin token. The token endpoint takes the admin token or a seeded offline token. Returns `401` in the OCM error format. | Not enforced (no OCM roles). |

## Stages per cloud

Every cloud checks a request in the same order (see [the request pipeline](architecture-details.md#request-pipeline)). Only authentication and authorization depend on `--enforce-auth`; the other checks always run.

| Stage | AWS | Azure | GCP | OCI | Kubernetes | OCM |
|---|---|---|---|---|---|---|
| Authenticate | SigV4 | bearer token claims | bearer token | request signature | cluster token | SSO access token |
| Admit | none | api-version of Resource Manager and Key Vault calls | none | none | none | none |
| Scope | region | subscription, resource group | project | compartment of a list | none | none |
| Authorize | IAM policies | not yet | not yet | not yet | not yet | not yet |
| Containers | none | provider registration, resource group | none | none | none | none |
| Locks | none | management locks | none | none | none | none |
| Audit | CloudTrail | Activity Log | Cloud Audit Logs | not yet | not yet | not yet |

CloudTrail records the calls a service answered, with `errorCode` and `errorMessage` for a failure, and the calls IAM denied. The Activity Log records writes, deletes and actions as `Started` and then `Succeeded` or `Failed`, and the ones refused for a missing resource group, an unregistered provider or a lock as `Failed`. No cloud records a request that failed authentication.

A request for something cloudemu does not serve also needs valid credentials. Only then does it get the not-implemented answer.

## OCI API keys

Under `--enforce-auth` create the first OCI user and API key with the admin token, then sign every call with the key as the OCI SDKs and CLI do:

```bash
curl -X POST http://localhost:4571/20160918/users -H "Authorization: Bearer devtoken" \
  -H "Content-Type: application/json" \
  -d '{"compartmentId":"<tenancy OCID>","name":"admin","description":"signs OCI calls"}'
curl -X POST http://localhost:4571/20160918/users/<user OCID>/apiKeys -H "Authorization: Bearer devtoken" \
  -H "Content-Type: application/json" -d "{\"key\": $(jq -Rs . < oci_api_key_public.pem)}"
```

The answer carries the key's `fingerprint`. Put the tenancy OCID, the user OCID, the fingerprint and the private key in the OCI config file. `UploadApiKey`, `ListApiKeys` and `DeleteApiKey` work through the SDKs too; a deleted key, or every key of a deleted user, stops signing at once.

## Kubernetes cluster tokens

Each kind of cluster takes the credentials its cloud hands out, the same ones on the Kubernetes listener and under `/k8s/` of every cloud port:

| Cluster | Accepted token |
|---|---|
| EKS | what `aws eks get-token` prints: a presigned STS URL signed for the cluster's name, valid for 15 minutes |
| GKE | a Google access token from the emulator, as `gke-gcloud-auth-plugin` gets one |
| AKS | the token in the kubeconfig of `az aks get-credentials --admin` (local accounts), unless `disableLocalAccounts` is set. A cluster with Microsoft Entra integration (`aadProfile`) also takes an Entra token for the AKS server application, as `kubelogin` gets it |
| ARO, ROSA | the token in the admin kubeconfig, or one the cluster's OAuth server minted |

The kubeconfig token of AKS, ARO and ROSA is minted for each cluster when it is created and survives snapshots and restarts. Real ARO and ROSA admin kubeconfigs carry a client certificate instead; the emulator uses the bearer token on purpose.

### OpenShift users

The OAuth server of an ARO or ROSA cluster checks passwords, also without `--enforce-auth`:

- ARO: `oc login -u kubeadmin` takes the password `az aro list-credentials` prints. Deleting the Secret `kubeadmin` in `kube-system` removes the user.
- ROSA: add an identity provider with `rosa create idp --type htpasswd`, or `POST /api/clusters_mgmt/v1/clusters/{id}/identity_providers`.
- Both: an htpasswd file with bcrypt lines in a Secret in `openshift-config`, named by the `OAuth` object `cluster`, works as on a real cluster.

An in-process server (`awsserver.New` and the others) with `K8sAPI` and `EnforceAuth` checks the same credentials. It knows only its own cloud's tokens. To serve one data plane on several clouds, build one server with `server/kubernetes.NewServer` and set it as `K8sServer` in the `Drivers` of each.

## ROSA (OpenShift Cluster Manager) tokens

Under `--enforce-auth` seed an offline token, then log in with it:

```bash
curl -X POST http://localhost:4566/_cloudemu/seed \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" -d '{"ocmOfflineTokens":["my-offline-token"]}'
curl -X POST http://localhost:4566/auth/realms/redhat-external/protocol/openid-connect/token \
  -d grant_type=refresh_token -d client_id=cloud-services -d refresh_token=my-offline-token
```

The answer holds an access token for `/api/clusters_mgmt/`, valid for 15 minutes. A service account sends the seeded token as its `client_secret`. `rosa login --token` reads the token it is given as a JWT, so seed one that has the form of a JWT with `"typ":"Offline"`. Tokens survive snapshots and restarts; the state file holds only a hash of an offline token.

## GCP service-account keys

Under `--enforce-auth` the first GCP request has to use the admin token as its bearer, which lets you create a service account and a key:

```bash
curl -X POST http://localhost:4569/v1/projects/my-proj/serviceAccounts \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d '{"accountId":"app-account"}'
curl -X POST http://localhost:4569/v1/projects/my-proj/serviceAccounts/app-account@my-proj.iam.gserviceaccount.com/keys \
  -H "Authorization: Bearer devtoken" | jq -r .privateKeyData | base64 -d > key.json
export GOOGLE_APPLICATION_CREDENTIALS=key.json
```

`keys.create` mints a real RSA key. The key file's `token_uri` points back at the emulator's own `/token` endpoint, so Google SDKs, `gcloud auth activate-service-account` and the `google` Terraform provider sign in the normal way. Snapshots carry these private keys and the access tokens the emulator issued, so a token keeps working after a restore or a restart until it expires.

`/token` (also `/oauth2/v4/token`) is served with or without `--enforce-auth`. It accepts the `jwt-bearer` grant only and answers Google's `invalid_grant` errors for a bad signature, an assertion older than an hour, a disabled key or a deleted service account. `generateAccessToken` returns a token that works against the other APIs.

`signBlob` and `signJwt` sign (RS256) with the account's Google-managed RSA key and return its `keyId`. The key is created on first use, is kept in snapshots, and shows up in `keys.list` as `SYSTEM_MANAGED`. It does not count toward the ten user-managed keys and cannot be deleted, enabled or disabled through the keys API. `keys.list` accepts distinct `keyTypes` filters. `keys.get` returns base64-encoded `publicKeyData` when requested with `publicKeyType=TYPE_X509_PEM_FILE` (certificate) or `TYPE_RAW_PUBLIC_KEY` (DER SubjectPublicKeyInfo). A JWT from `signJwt` with the right claims is accepted as a bearer and at `/token`. The account's public keys are served without a token, as on `www.googleapis.com`:

```bash
curl http://localhost:4569/service_accounts/v1/metadata/x509/app-account@my-proj.iam.gserviceaccount.com   # X.509 certificates
curl http://localhost:4569/service_accounts/v1/metadata/raw/app-account@my-proj.iam.gserviceaccount.com    # modulus and exponent
curl http://localhost:4569/service_accounts/v1/jwk/app-account@my-proj.iam.gserviceaccount.com             # JSON Web Key Set
```

`AssumeRole` follows the role's trust policy. Signed `AssumeRoleWithWebIdentity` and `AssumeRoleWithSAML` calls are refused. The `/_cloudemu` admin endpoints, except `health`, require the admin token.

## Limits

- Principals with no policies attached, and the root identity, are unrestricted. Real AWS denies a principal with no policies.
- REST services without per-operation checks only accept a service-wide grant such as `eks:*`.
- Azure token signatures are not verified, because cloudemu does not hold Azure AD's signing keys.
- Accepted Azure audiences are the Resource Manager and Graph audiences, Azure data-plane hosts, and the emulator's own address (host and port of the request). cloudemu's token endpoint sets `aud` from the requested `scope` or `resource`, as Entra does (`https://storage.azure.com/.default` gives `https://storage.azure.com`), and uses its own address when the request names neither. So `az login` and the `azurerm` provider keep working with `--enforce-auth`, and a storage or Key Vault token is accepted on a storage account or vault host. The Azure metadata, OpenID discovery and token endpoints stay open without a token. The device code, authorize and logout endpoints answer a JSON `invalid_request` error, because only the client credentials flow is emulated.
- GCP checks authentication only. Roles and project IAM bindings are not evaluated, so any authenticated caller can do anything.
- GCP API keys (`?key=`) are not supported under `--enforce-auth` and get `401`. Public objects (`allUsers`) are not honoured either.
- GCP token endpoint (POST), API discovery, service-account public keys and `/_cloudemu` are reachable without a token. GCS signed URLs are not verified, so under `--enforce-auth` they need a bearer token too. Deleting or disabling a service account stops its issued tokens at once. Undelete restores its keys. Creating a new account with the same email revokes old access tokens and starts with no keys. User credentials (`authorized_user`), workload identity federation and ID tokens are not emulated. Google-managed keys are not rotated, and `signJwt` never adds a missing `exp` claim (the deprecated `iam.googleapis.com` method does).
- The GCP gRPC port (the Bigtable admin API) takes the same bearer tokens as the REST port and answers `UNAUTHENTICATED` without one. Clients that dial through `BIGTABLE_EMULATOR_HOST` send no credentials, so they need per-RPC credentials or a server without `--enforce-auth`. Health checks and reflection stay open.
- OCI checks authentication only: IAM policies are not evaluated. Instance, resource and security-token principals are not emulated.
- Kubernetes checks authentication only: there is no RBAC. The OpenShift OAuth server knows `kubeadmin` and the users of htpasswd identity providers (bcrypt only); other provider types are stored but sign nobody in.
- `--enforce-auth` is for testing auth behavior locally. It is not a security boundary.
