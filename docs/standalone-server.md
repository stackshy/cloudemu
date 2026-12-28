# The server

`cloudemu serve` runs your local cloud. It listens on one port per cloud, and any app, CLI or SDK can talk to it.

```
   AWS CLI, boto3, Terraform ----> :4566  AWS         +------------+
   az, Azure SDKs            ----> :4568  Azure       |            |
   Google SDKs               ----> :4569  GCP         |  cloudemu  |
   kubectl, client-go        ----> :4570  Kubernetes  |   serve    |
   OCI SDKs                  ----> :4571  OCI         +------------+
```

Azure and Kubernetes speak HTTPS, the others HTTP. OCI is off unless you start it with `--providers aws,azure,gcp,oci`.

## Install & run

```sh
brew install stackshy/tap/cloudemu
cloudemu serve
```

Or without Homebrew:

```sh
curl -fsSL https://raw.githubusercontent.com/stackshy/cloudemu/HEAD/install.sh | sh
go install github.com/stackshy/cloudemu/v2/cmd/cloudemu@latest
```

The script checks the download against its SHA-256. You can give it a version (`| sh -s -- v2.5.0`) or a directory (`| INSTALL_DIR="$HOME/bin" sh`). Binaries for every platform are on the [releases page](https://github.com/stackshy/cloudemu/releases).

If a port is taken, `cloudemu doctor` tells you which one. Move it with `--aws-port`, `--azure-port`, `--gcp-port`, `--k8s-port` or `--oci-port`.

### Docker

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

In a checkout, `docker compose up` does the same. From a Go test suite, the [Testcontainers module](../contrib/testcontainers) starts and stops the container for you.

To use the cluster of a container from another machine, add `--advertise-host <name-or-ip>`. That address then goes into the kubeconfig. Without it the kubeconfig says `127.0.0.1`, which is right for `kubectl` on the same machine.

## Point your tools at it

```sh
eval "$(cloudemu env)"
aws s3 mb s3://demo
```

`cloudemu env` prints the `export` lines for AWS. For the other clouds and for SDK code, see [Connect your app](integration.md). For Terraform and the Azure CLI, see [Terraform](terraform.md).

### Trusting the Azure self-signed cert (any language)

CloudEmu makes a new certificate for the Azure port at every start. On your own machine it is fine to skip the check:

- `curl`: add `-k`, as in `curl -k https://localhost:4568/...`
- Node.js: set `NODE_TLS_REJECT_UNAUTHORIZED=0`
- Python: `connection_verify=False` in the Azure SDK, `verify=False` in `requests`
- Go: `&tls.Config{InsecureSkipVerify: true}` in the HTTP transport
- .NET: `ServerCertificateCustomValidationCallback = (_, _, _, _) => true`

To check it properly, let CloudEmu write the certificate to a file with `--azure-cert-file azure.pem` and trust that file. You can also bring your own with `--tls-cert cert.pem --tls-key key.pem`. The certificate is for `localhost`, `127.0.0.1` and `::1`. Add other names with `--tls-host myhost.local`.

## Run it in the background

On Linux and macOS:

```sh
cloudemu start       # prints the addresses and gives you your terminal back
cloudemu status
cloudemu logs -f
cloudemu stop
cloudemu delete      # stop, and remove the log and the saved state
```

`start` takes the same flags as `serve`. Its files are in `~/.cloudemu`. To use another place, add `--home <dir>` to each of these commands.

## Keep your data

```sh
cloudemu start --persist
```

Your buckets, tables and machines are back after `cloudemu stop` and `cloudemu start --persist`, with the same IDs and contents. While it runs it saves every 15 seconds, so a crash costs you little.

With Docker, keep the state in a volume:

```sh
docker run -p 4566:4566 -v cloudemu-data:/data ghcr.io/stackshy/cloudemu:latest \
  serve --host 0.0.0.0 --persist --state-file /data/state.json
```

[Persistence](persistence.md) has the rest: when it saves, what it keeps and what to do about a damaged file.

### Named snapshots (`snapshot save` / `load` / `list` / `delete`)

A snapshot is a state you can go back to:

```sh
cloudemu snapshot save baseline
# try something destructive
cloudemu snapshot load baseline
```

`load` replaces everything, so what you made since then is gone. Each snapshot is a JSON file in `~/.cloudemu/snapshots`. Send it to a teammate, and they can load it too.

These commands use the server you started with `cloudemu start`. For any other server, a container for example, [Persistence](persistence.md) shows the same over HTTP.

## Resetting state between tests (`/_cloudemu`)

Every port also answers a few calls of our own, under `/_cloudemu`. Tests use them to start clean:

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

This empties all clouds, whichever port you call. To load test data, write it down once:

```json
{
  "buckets": [
    { "name": "app-data", "objects": [{ "key": "config.yaml", "body": "port: 8080" }] }
  ],
  "tables": [
    { "name": "users", "partitionKey": "id", "items": [{ "id": "u1", "name": "Ada" }] }
  ],
  "secrets": [{ "name": "db-password", "value": "s3cr3t" }],
  "instances": [{ "imageId": "ami-123", "instanceType": "t3.micro", "count": 2 }]
}
```

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/seed --data @fixtures.json
```

`seed` fills only the cloud whose port you call. The same file makes S3 buckets on 4566, Blob containers on 4568 and Cloud Storage buckets on 4569.

To load data at every start, put the files into `~/.cloudemu/init.d` and use `cloudemu start`, or name a directory with `cloudemu serve --init-dir ./fixtures`. The files are loaded into every cloud, in the order of their names.

### Under `--enforce-auth`

With `--enforce-auth`, CloudEmu checks credentials ([Auth](auth.md)). The `/_cloudemu` calls, except `health`, then need the admin token:

```sh
cloudemu serve --enforce-auth --admin-token devtoken
curl -X POST http://127.0.0.1:4566/_cloudemu/reset -H "Authorization: Bearer devtoken"
```

If you don't choose a token, `serve` prints a random one. `cloudemu start` writes it to `~/.cloudemu/admin-token`, and the other commands find it there.

Someone has to have the first AWS key. Create it with a seed, then use it to make the others:

```json
{ "iamUsers": [{ "name": "admin", "accessKeys": [
    { "accessKeyId": "AKIAADMIN00000000001", "secretAccessKey": "change-me" } ] }] }
```

On OCI, seed the first user with the public half of its API signing key. `id` is the user OCID in your OCI config file:

```json
{ "ociUsers": [{ "id": "ocid1.user.oc1..aaaaaaaaexample", "name": "admin",
    "apiKeys": ["-----BEGIN PUBLIC KEY-----\n...\n-----END PUBLIC KEY-----"] }] }
```

## Useful commands

Like `snapshot`, these talk to the server you started with `cloudemu start`.

**Why can't my app reach the database?** `net` reads your security groups and answers:

```
$ cloudemu net can-connect i-app i-db --port 5432
NO: no ingress rule allows tcp:5432 from 10.0.1.4
```

[Topology](topology.md) explains what it looks at.

**What would this cost?** `cloudemu cost` adds up the machines, databases, disks, IP addresses and stored files you created, at typical list prices. It is a rough number to catch an expensive mistake. Requests, traffic and free tiers are not in it.

**What if AWS fails?** `cloudemu inject` makes chosen calls fail, and `cloudemu chaos` slows a service down or takes it offline for a while. See [Chaos](chaos.md).

## Real engines

This server keeps everything in memory and runs none of your code. The `:engines` image runs real databases, Redis, Lambda functions and containers. See [Real engines](real-engines.md).

## Flags

Without any flags you get AWS, Azure, GCP and Kubernetes on `127.0.0.1`, nothing saved and nobody asked for credentials. These are the flags you are most likely to want:

- `--providers aws,gcp` starts only the clouds you name.
- `--host 0.0.0.0` lets other machines in.
- `--region eu-west-1` is the region of calls that name none. Otherwise it's `us-east-1`.
- `--project-id` names the GCP project that exists from the start. Otherwise it's `cloudemu-local`.
- `--azure-subscription` names the Azure subscription that exists. Otherwise its ID is all zeros. Repeat the flag for more.
- `--persist --state-file ./state.json` saves the state to a file. With `cloudemu start`, `--persist` is enough.
- `--enforce-auth` checks credentials.
- `--latency 20ms` makes every request slower.
- `--async-settle` leaves new resources in `creating` or `pending` for a moment, as in the cloud.
- `--log-requests` prints every request.

All the others, such as `--vcr` and the Kubernetes ones, are in the [server reference](standalone-server-reference.md). `cloudemu serve -h` lists them too.
