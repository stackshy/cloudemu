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
| AWS | SigV4 signature from a registered IAM access key or an STS temporary (`ASIA`) credential. Unknown or expired sessions are rejected, as are requests outside a 5-minute clock skew. Returns `403`. | IAM policies, explicit deny overriding allow. Per operation for query and JSON-RPC services; per resource for S3 (bucket and object ARNs), Lambda (including resource-based policies and function URLs), Route 53 and CloudFront; service level for other REST services. |
| Azure | `Authorization: Bearer` token with an accepted audience, unexpired `exp` and a principal claim. Returns `401`. | Not enforced (no RBAC). |
| GCP, OCI, Kubernetes | Not enforced. | Not enforced. |

`AssumeRole` follows the role's trust policy. Signed `AssumeRoleWithWebIdentity` and `AssumeRoleWithSAML` calls are refused. The `/_cloudemu` admin endpoints, except `health`, require the admin token.

## Limits

- Principals with no policies attached, and the root identity, are unrestricted. Real AWS denies a principal with no policies.
- REST services without per-operation checks only accept a service-wide grant such as `eks:*`.
- Azure token signatures are not verified, because cloudemu does not hold Azure AD's signing keys.
- Accepted Azure audiences are the Resource Manager and Graph audiences, Azure data-plane hosts, and the emulator's own address (host and port of the request). cloudemu's token endpoint sets `aud` from the requested `scope` or `resource`, as Entra does (`https://storage.azure.com/.default` gives `https://storage.azure.com`), and uses its own address when the request names neither. So `az login` and the `azurerm` provider keep working with `--enforce-auth`, and a storage or Key Vault token is accepted on a storage account or vault host. The Azure metadata, OpenID discovery and token endpoints stay open without a token. The device code, authorize and logout endpoints answer a JSON `invalid_request` error, because only the client credentials flow is emulated.
- `--enforce-auth` is for testing auth behavior locally. It is not a security boundary.
