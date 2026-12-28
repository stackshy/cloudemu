# cloudemu-server — batteries-included wire server

`cloudemu-server` is the CloudEmu standalone wire-protocol server **with real
data-plane engines wired in** — the thing `cloudemu serve` cannot do on its own.

The core `cloudemu` module is deliberately dependency-free, so the real engines
(embedded Postgres, miniredis, a subprocess function runner, and the Docker-backed
MySQL/compute/container engines) live in `contrib/realengine` and
`contrib/dockerengine`. This binary is a **separate module** that composes them
onto the AWS/GCP/Azure wire servers, so a client points real SDKs/CLIs at the
emulator and runs **real** workloads (real SQL, real Redis commands, real
containers) against it.

With no engine flags it is identical to `cloudemu serve`: pure in-memory, no
external processes.

## Run

```bash
# In-memory (same as `cloudemu serve`):
go run .

# Real Postgres + real Redis (no Docker needed — embedded Postgres + miniredis):
go run . --db=postgres --cache=redis

# Persist object-storage bytes to a real local filesystem (no Docker):
go run . --storage=localfs --storage-dir ./objects

# Add the OCI endpoint and the shared Kubernetes data-plane:
go run . --providers aws,azure,gcp,oci --k8s-port 4570

# Everything real (Docker required for compute/containers):
go run . --all-real
```

Then point your tools at the printed endpoints:

```bash
eval "$(cloudemu env)"
```

### Docker

The batteries-included image is published to GHCR as
**`ghcr.io/stackshy/cloudemu:engines`** (the `:engines` variant of the root
`ghcr.io/stackshy/cloudemu` in-memory image; versioned tags are
`:vX.Y.Z-engines` / `:X.Y-engines`). It bundles `python3` and `nodejs` so the
subprocess functions engine (`--functions=subprocess`) works out of the box, and
exposes AWS (4566), Azure (4568), GCP (4569), Kubernetes (4570) and OCI (4571).

```bash
docker pull ghcr.io/stackshy/cloudemu:engines

# No-arg run is pure in-memory (identical to `cloudemu serve`); every engine
# defaults to off until you opt in:
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 \
  ghcr.io/stackshy/cloudemu:engines

# Real Postgres + Redis via env (no Docker socket needed):
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 \
  -e CLOUDEMU_DB=postgres -e CLOUDEMU_CACHE=redis \
  ghcr.io/stackshy/cloudemu:engines

# Docker-backed engines need the host docker socket:
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -e CLOUDEMU_DB=mysql -e CLOUDEMU_CONTAINERS=docker \
  ghcr.io/stackshy/cloudemu:engines
```

Or build it yourself from the **repository root** (the module `replace`s the core
and engine modules by relative path, so the build context must be the repo root,
not `contrib/server`):

```bash
docker build -f contrib/server/Dockerfile -t cloudemu-server .
```

Without the socket mount, Docker-backed engines **degrade to in-memory** (see the
MODE banner section) rather than failing — so the same `docker run` works with or
without the mount.

The server in the image runs as the unprivileged user `cloudemu` (uid/gid
10001), because the embedded Postgres engine refuses to run as root. The
container starts as root only long enough for its entrypoint to give `cloudemu`
the group that owns a mounted docker socket (`/var/run/docker.sock`, or the path
in `DOCKER_HOST=unix://...`), then drops to `cloudemu`; so the socket mount above
needs no `--group-add`. Other ways to run it:

- `--user 10001` (or any non-root uid) skips that step. To use a docker socket
  then, add its group yourself: `--group-add "$(stat -c %g /var/run/docker.sock)"`.
  `HOME` is `/home/cloudemu` for every uid, and any uid can write there. A uid
  with no entry in the image's `/etc/passwd` gets one through nss_wrapper (initdb
  refuses a uid it cannot look up), so the embedded Postgres engine works with
  `--user "$(id -u)"` or `--user "$(id -u):$(id -g)"` too.
- Every path the server writes must be writable by that user: `--state-file`
  (with `--persist`), `--vcr-cassette` (with `--vcr record`) and `--storage-dir`.
  The image has `/data`, owned by 10001; a new named volume mounted there takes
  that owner, for example
  `-v cloudemu-data:/data --persist --state-file /data/state.json`. The default
  temporary directory is writable too.
- A volume or bind mount that an older (root) image wrote is owned by root, so
  the save fails with `permission denied`. Give it to 10001 once:
  `docker run --rm -v cloudemu-data:/data --entrypoint chown ghcr.io/stackshy/cloudemu:engines -R 10001:10001 /data`
  (for a bind mount, `sudo chown -R 10001:10001 <dir>` on the host).
- Running the binary as root (for example `--entrypoint cloudemu-server`) makes
  `--db=postgres` fall back to in-memory, and `--db=both` keeps only MySQL real;
  the MODE banner says so.

> **Security note:** mounting `/var/run/docker.sock` grants the container
> root-equivalent control of the host Docker daemon. Do it only for local dev on
> a machine you trust; never mount the raw socket in shared or multi-tenant CI —
> use a socket-proxy that restricts the API surface instead. If you cannot mount
> a socket, just leave the Docker-backed engines off (or let them degrade) and use
> the no-Docker engines (`postgres`, `redis`, `subprocess`, `localfs`).

## Engine flags / env

Each capability is independently selectable; all default to `off` (in-memory).
Flags override the environment variable.

| Flag           | Env                    | Values                     | Backing                                                                 |
|----------------|------------------------|----------------------------|-------------------------------------------------------------------------|
| `--db`         | `CLOUDEMU_DB`          | `off\|postgres\|mysql\|both` | postgres = embedded Postgres (no Docker); mysql/both = Docker MySQL      |
| `--cache`      | `CLOUDEMU_CACHE`       | `off\|redis`               | in-process Redis (miniredis, no Docker)                                 |
| `--functions`  | `CLOUDEMU_FUNCTIONS`   | `off\|subprocess`          | subprocess function runner (no Docker)                                  |
| `--compute`    | `CLOUDEMU_COMPUTE`     | `off\|docker`              | Docker-backed VM boot (Docker required)                                 |
| `--containers` | `CLOUDEMU_CONTAINERS`  | `off\|docker`              | Docker-backed container workloads (Docker required)                     |
| `--storage`    | `CLOUDEMU_STORAGE`     | `off\|localfs`             | persist object-storage bytes (S3/Blob/GCS) to a real local filesystem (no Docker) |
| `--all-real`   | —                      | —                          | postgres + redis + subprocess + docker compute + docker containers + localfs storage |

`--storage-dir` sets the root directory for `--storage=localfs` (default: a
temporary directory). With `--persist` it is required: a temporary directory is
gone after a restart, while the state file still points at its objects. The
layout is in [Real engines](../../docs/real-engines.md).

### Startup MODE banner & docker-socket degrade

At startup the server prints a per-capability **MODE banner** showing what each
engine resolved to:

```
engines:
  db          real (embedded postgres)
  cache       real (miniredis)
  functions   off
  compute     fell-back-to-memory (no docker socket)
  containers  off
  storage     real (localfs)
```

A Docker-backed selection (`--db=mysql`, `--db=both`, `--compute=docker`,
`--containers=docker`) **degrades to in-memory** — rather than failing — when the
Docker daemon does not answer (`docker version` fails within a few seconds, as
it does in the `:engines` image when no socket is mounted): that capability
drops its real engine, the banner row reads `fell-back-to-memory (no docker
socket)`, and one warning line is written to stderr, followed by a hint to mount
`-v /var/run/docker.sock:/var/run/docker.sock`. This keeps a socket-less `docker run` booting instead of
crashing. The MODE table is suppressed under `--quiet`; the degrade warnings are
not. The embedded Postgres engine cannot run as root (Postgres' `initdb` refuses
it), so when the server runs as root `--db=postgres` degrades the same way with
the reason `embedded postgres cannot run as root`, and `--db=both` keeps only the
Docker MySQL half real. The other non-Docker engines (`redis`, `subprocess`,
`localfs`) never degrade.

## Other flags

Flag names and defaults mirror `cloudemu serve`.

| Flag                  | Default                                  | Meaning                                    |
|-----------------------|------------------------------------------|--------------------------------------------|
| `--providers`         | `aws,azure,gcp`                          | providers to start (`aws,azure,gcp,oci`; OCI opt-in) |
| `--host`              | `127.0.0.1`                              | bind host (`0.0.0.0` exposes on network)   |
| `--advertise-host`    | *(derives from `--host`)*                | host the Kubernetes endpoint is advertised at (its kubeconfig/TLS cert) |
| `--aws-port`          | `4566`                                   | AWS endpoint (HTTP)                        |
| `--azure-port`        | `4568`                                   | Azure endpoint (HTTPS, self-signed)        |
| `--gcp-port`          | `4569`                                   | GCP endpoint (HTTP)                        |
| `--oci-port`          | `4571`                                   | OCI endpoint (HTTP; only bound when `oci` is in `--providers`) |
| `--k8s-port`          | `4570`                                   | shared Kubernetes data-plane (HTTPS); empty disables it |
| `--account-id`        | `000000000000`                           | AWS/GCP/OCI account id                      |
| `--azure-subscription`| `00000000-0000-0000-0000-000000000000`   | Azure subscription id that exists (GUID), repeatable |
| `--region`            | `us-east-1`                              | default region                             |
| `--project-id`        | `cloudemu-local`                         | GCP project id                             |
| `--gcp-project`       | *(none)*                                 | another GCP project that exists from the start (repeatable) |
| `--latency`           | `0`                                      | artificial latency added to every emulated call (e.g. `20ms`) |
| `--tls-cert`          | *(self-signed)*                          | PEM cert file for the Azure HTTPS endpoint |
| `--tls-key`           | *(self-signed)*                          | PEM key file matching `--tls-cert`         |
| `--tls-host`          | —                                        | extra SAN host/IP for the self-signed cert (repeatable) |
| `--azure-cert-file`   | *(none)*                                 | write the certificate the Azure HTTPS endpoint serves (PEM) to this path, so local tools can trust it |
| `--log-requests`      | `false`                                  | log every HTTP request (method, path, status, duration) |
| `--quiet`             | `false`                                  | suppress the startup banner                |
| `--enforce-auth`      | `false`                                  | require authentication on each request (AWS SigV4 → 403 on an unregistered key; Azure Bearer-claims; GCP emulator-issued bearer; OCI request signature from a known API key; Kubernetes cluster token), then IAM authorization for AWS (see below). The `/_cloudemu` admin endpoints then need `--admin-token` |
| `--admin-token`       | *(random)*                               | with `--enforce-auth`, the bearer token for `/_cloudemu/*` (all but `health`). Unset: a random token is generated and printed once (env `CLOUDEMU_ADMIN_TOKEN`) |
| `--admin-token-file`  | *(none)*                                 | with `--enforce-auth`, write the admin token to this file (mode 0600) instead of printing it (env `CLOUDEMU_ADMIN_TOKEN_FILE`) |
| `--endpoints-file`    | *(none)*                                 | write the resolved endpoints as JSON to this path |
| `--shutdown-timeout`  | `10s`                                    | time a stop has for open requests; with `--persist` the last 4 s of it (at most half) are kept for the final save |

The OCI endpoint (`--providers` includes `oci`) and the shared Kubernetes
data-plane (`--k8s-port`) are wired through the same `server/serverkit` assembly
as `cloudemu serve`. The Kubernetes port serves HTTPS with its own self-signed
serving certificate (`--tls-cert`/`--tls-key` apply only to the Azure endpoint).

### IAM authorization under `--enforce-auth`

With `--enforce-auth`, every signed AWS request is also checked against the
caller's IAM policies. The check is bound to the service handler that will
actually run the request, so neither the SigV4 signing scope nor a forged
`X-Amz-Target` header can change which action is checked.

- Query services (IAM, STS, EC2 and Auto Scaling, RDS, Redshift, ElastiCache,
  ELBv2, SNS, CloudFormation, CloudWatch), SageMaker, and the JSON-RPC
  services are checked per operation, for example `iam:CreateUser` or
  `autoscaling:CreateAutoScalingGroup`. A denied EC2 call returns
  `UnauthorizedOperation`, and other query services return `AccessDenied`.
  `sts:GetCallerIdentity` needs no permission, and `sts:GetSessionToken` is
  blocked only by an explicit `Deny`.
- S3 is checked per operation on the bucket ARN (`arn:aws:s3:::bucket`) or
  object ARN (`arn:aws:s3:::bucket/key`), for path-style, virtual-hosted and
  presigned requests. Virtual-hosted means a Host of `<bucket>.s3.localhost`,
  `<bucket>.s3.localhost.localstack.cloud` or one of the AWS S3 endpoint forms
  (`<bucket>.s3.amazonaws.com`, `<bucket>.s3.<region>.amazonaws.com`,
  `<bucket>.s3-<region>.amazonaws.com`); every other Host is path-style. A
  presigned URL needs `X-Amz-Expires` between 1 and 604800 seconds, and an S3
  request carrying an `x-amz-*` header that is not signed is refused. CopyObject and UploadPartCopy also need `s3:GetObject`
  on the source. A DeleteObjects request is checked key by key, and one
  denied key denies the whole request (real S3 deletes the allowed keys and
  reports the others). Bucket policies are not evaluated yet.
- Lambda is checked per operation on the function ARN, or the version or alias
  ARN when the request names one (`function:name:prod`); layers on the layer or
  layer version ARN, and event source mappings on their ARN. Lambda condition
  keys such as `lambda:FunctionUrlAuthType`, `lambda:Principal`,
  `lambda:FunctionArn` and `lambda:Layer`, and the `aws:RequestTag`,
  `aws:TagKeys` and `aws:ResourceTag` keys, are set. Creating a function with
  tags also needs `lambda:TagResource`, and with layers `lambda:GetLayerVersion`
  on each layer version. `Invoke` is also allowed when the function's
  resource-based policy names the caller's user or role session ARN. A function
  URL with `AWS_IAM` auth needs `lambda:InvokeFunctionUrl` and
  `lambda:InvokeFunction`; one with `NONE` auth is called without a signature,
  and only when the function's resource-based policy grants both actions to
  `*` (as `aws lambda add-permission --principal '*'` does); otherwise it
  answers 403 Forbidden.
- Route 53 is checked per operation on the hosted zone, health check or
  change ARN (`arn:aws:route53:::hostedzone/Z1`, no region or account).
  `ChangeResourceRecordSets` sets `route53:ChangeResourceRecordSetsActions`,
  `route53:ChangeResourceRecordSetsRecordTypes` and
  `route53:ChangeResourceRecordSetsNormalizedRecordNames` (lower case, no
  trailing dot, other characters as `\ooo` octal escapes, so `*` is `\052`).
  The VPC operations set `route53:VPCs` (`VPCId=<id>,VPCRegion=<region>`), and
  creating a private zone or associating a VPC also needs `ec2:DescribeVpcs`.
- CloudFront is checked per operation on the distribution ARN
  (`arn:aws:cloudfront::<account>:distribution/<id>`); invalidations are
  checked on their distribution. `CreateDistribution` and `ListDistributions`
  take no resource. `CreateDistributionWithTags` also needs
  `cloudfront:TagResource`, checked on `distribution/*` since the id is not
  known yet. The `aws:RequestTag`, `aws:TagKeys` and `aws:ResourceTag` keys are
  set.
- The other REST services (API Gateway, EKS and the rest) are checked at
  service level for now. A request passes only when the
  caller's policies allow every action of that service on every resource, such
  as `eks:*` on `*` or `AdministratorAccess`. **A fine-grained or
  resource-scoped policy on one of these services is denied until that service
  gets per-operation checks.** A `Deny` that touches the service also denies
  the request.
- The account root and IAM users with no policies are unrestricted, so a
  freshly created user can bootstrap others. Role sessions are always
  evaluated on the role's policies.
- `sts:AssumeRole` is decided by the role's trust policy for the real caller.
  A trust that names the caller's user, role session or federated user ARN is
  enough on its own; one that names the caller's role ARN still needs the
  role's permissions boundary to allow `sts:AssumeRole`; one that names the
  account (`arn:aws:iam::ACCOUNT:root`) also needs an identity policy that
  allows it. A user or role named in a trust policy is bound to that entity:
  deleting it and creating another with the same name does not inherit the
  trust. Trust conditions such as `sts:ExternalId` are
  checked, passing tags needs `sts:TagSession` and passing a source identity
  needs `sts:SetSourceIdentity`. The `RoleArn` must match the role's ARN,
  including its account and path.
- Temporary credentials are limited like in AWS: `GetFederationToken`
  credentials cannot call IAM or STS (except `GetCallerIdentity`),
  `GetSessionToken` credentials cannot call IAM or STS (except `AssumeRole`
  and `GetCallerIdentity`), and role sessions cannot call `GetSessionToken` or
  `GetFederationToken`.
- Signed `AssumeRoleWithWebIdentity` and `AssumeRoleWithSAML` calls are
  refused, because the token or assertion is not validated yet.
- Calls to an API Gateway REST method with authorization type `AWS_IAM` need a
  valid signature and `execute-api:Invoke` on the method ARN. API resource
  policies are not evaluated.
- Operations AWS serves without credentials (Cognito sign-in, other API Gateway
  invokes) and the Kubernetes data plane are not IAM-authorized. The
  `/_cloudemu/*` admin endpoints use the admin token instead (next section).

### Admin token and the first IAM user

Under `--enforce-auth` every `/_cloudemu/*` endpoint except `health` needs
`Authorization: Bearer <admin token>`, and answers `401` without it. That
covers `snapshot` (which returns IAM secret keys), `reset`, `seed`, `cost`,
`net/*` and the named snapshots. `health` stays open for liveness probes.

Pass the token with `--admin-token` or `CLOUDEMU_ADMIN_TOKEN`. If you set
neither, serve generates a random one and prints it once on stderr, or writes
it to `--admin-token-file` (mode 0600) when that is set. Without
`--enforce-auth` the token is ignored and the control plane stays open, as
before.

There is no unsigned way to create an IAM access key under `--enforce-auth`,
so use the admin token to seed the first user with a key you choose:

```bash
export CLOUDEMU_ADMIN_TOKEN=$(openssl rand -hex 32)
go run . --enforce-auth &

curl -X POST http://127.0.0.1:4566/_cloudemu/seed \
  -H "Authorization: Bearer $CLOUDEMU_ADMIN_TOKEN" \
  -d '{"iamUsers":[{"name":"admin","accessKeys":[
        {"accessKeyId":"AKIAADMIN00000000001","secretAccessKey":"change-me"}]}]}'

AWS_ACCESS_KEY_ID=AKIAADMIN00000000001 AWS_SECRET_ACCESS_KEY=change-me \
  aws --endpoint-url http://127.0.0.1:4566 iam create-user --user-name app
```

A user with no policies is unrestricted, so this one can create the rest over
the normal IAM API. The same `iamUsers` fixture works in `--init-dir`.

## Admin, persistence & seeding

At parity with `cloudemu serve`, these flags are threaded through to the shared
`server/serverkit` assembly:

| Flag                     | Default | Meaning                                                            |
|--------------------------|---------|--------------------------------------------------------------------|
| `--admin`                | `true`  | mount the `/_cloudemu` control plane (`reset`, `health`, `seed`, `snapshot`) for test isolation |
| `--persist`              | `false` | restore state from `--state-file` on startup and save it on shutdown (includes object bodies) |
| `--state-file`           | *(none)*| path to the state file; the state is in `<state-file>.d` next to it (**required** with `--persist`) |
| `--persist-metadata-only`| `false` | persist resource structure but write no new object bodies (smaller state)|
| `--init-dir`             | *(none)*| apply every `*.json` seed fixture in this directory on startup      |

```bash
# Isolated test runs: POST /_cloudemu/reset between suites to wipe state.
go run . --admin

# Persist state across restarts:
go run . --persist --state-file ./state.json

# Seed fixtures on boot:
go run . --init-dir ./fixtures
```

`--admin` is on by default; on a non-loopback `--host` it prints a warning, since
`POST /_cloudemu/reset` wipes all state and `GET /_cloudemu/snapshot` dumps it
(secrets included) to any caller. Pass `--enforce-auth` to put it behind the
admin token, or `--admin=false` to disable it.

The Azure endpoint serves HTTPS with an in-memory self-signed certificate
(covering `localhost` and the loopback IPs); clients must trust it or skip
verification.

`POST /_cloudemu/reset` keeps the engines running and empties them: it drops the
provisioned databases, stops the Redis servers and containers, and removes the
deployed functions. The bytes of `--storage=localfs` stay.

On `SIGINT`/`SIGTERM` the server drains in-flight requests, writes the final
save, then closes each engine once, so embedded Postgres, miniredis and any
Docker containers are freed.
