# Run the server

`cloudemu serve` runs in your terminal until you stop it. `cloudemu start` does the same in the background:

```sh
cloudemu start       # prints the addresses
cloudemu status
cloudemu logs -f
cloudemu stop
```

Both take the same options. For all of them, run `cloudemu serve --help`. These are the ones people use most:

- `--providers aws,azure,gcp,oci` picks the clouds. Without it you get all but OCI.
- `--host 0.0.0.0` lets other machines in. Without it, only your own can connect.
- `--aws-port 5566` moves a port. There is one of these for each cloud.
- `--region`, `--project-id` and `--azure-subscription` set the region, project and subscription you work in.
- `--persist` [keeps your data](#keep-your-data).
- `--init-dir ./fixtures` [loads test data](#load-test-data) at the start.
- `--enforce-auth` [checks credentials and IAM policies](features.md#test-your-iam-policies).
- `--log-requests` prints every request. Handy when you wonder whether your app reaches CloudEmu at all.

Something doesn't start? `cloudemu doctor` tells you whether a port is taken.

## Load test data

Write down what every test needs:

```json
{
  "buckets": [
    { "name": "app-data", "objects": [{ "key": "config.yaml", "body": "port: 8080" }] }
  ],
  "tables": [
    { "name": "users", "partitionKey": "id", "items": [{ "id": "u1", "name": "Ada" }] }
  ],
  "secrets": [{ "name": "db-password", "value": "s3cr3t" }]
}
```

Then send it to the cloud you want to fill:

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/seed --data @fixtures.json
```

On port 4566 this makes S3 buckets and DynamoDB tables. The same file on 4569 makes Cloud Storage buckets and Firestore collections.

On GCP, each table maps to a collection in the default Firestore database. A table with only a partition key uses that value as the document ID; numbers are written as fixed decimal values (`1000000`, not `1e+06`) and booleans as `true` or `false`. When a table also has a sort key, the document ID is `k:<partition>.<sort>`. Bytes outside the ASCII unreserved set are percent-encoded, and `%`, `.` and `/` are always encoded, so different key pairs cannot collide on the separator. Key values must be non-empty strings, booleans or numbers.

To load files at every start, put them in a folder and add `--init-dir <folder>`. They go into every cloud that is running.

## Empty it

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

This empties all clouds, whichever port you call. It takes no time worth mentioning, so call it before every test.

## Keep your data

Without any option, everything is gone when the server stops. With `--persist` it comes back:

```
   your app --> CloudEmu (memory)
                    |
                    |  every 15 seconds, and when you stop it
                    v
                 state file
                    |
                    |  at the next start
                    v
                CloudEmu (memory)
```

```sh
cloudemu start --persist
```

`start` keeps the files in `~/.cloudemu`. With `serve` and Docker you choose the place:

```sh
cloudemu serve --persist --state-file ./state.json

docker run -p 4566:4566 -v cloudemu-data:/data cloudemu/cloudemu \
  serve --host 0.0.0.0 --persist --state-file /data/state.json
```

- `--state-file` names the file. Next to it you get a folder, `state.json.d`. The two belong together, so move or delete them together.
- `--persist-interval 5s` saves more often. After a crash you lose at most that much.

> **A saved state contains your secrets.** Passwords and access keys are in there, unencrypted. Don't commit it.

CloudEmu reads only the format of its own version. After an update it may ask you to start with an empty state.

## Save points

Sometimes you want to go back to a certain moment, for example a prepared database that every test run starts from:

```sh
cloudemu snapshot save baseline
# run something destructive
cloudemu snapshot load baseline
```

`load` replaces everything you have now. `cloudemu snapshot list` shows your save points.

This also undoes a `terraform destroy`. Keep Terraform's state in cloudemu as well, so that both go back together and `terraform plan` finds no changes:

```hcl
terraform {
  backend "s3" {
    bucket         = "tf-state" # create it first: aws s3 mb s3://tf-state
    key            = "app.tfstate"
    use_path_style = true
  }
}
```

The backend and the AWS provider both read `AWS_ENDPOINT_URL`, which `eval "$(cloudemu env)"` sets.

These commands need a server from `cloudemu start`. For `serve` and Docker, use HTTP:

```sh
curl http://127.0.0.1:4566/_cloudemu/snapshot > backup.json
curl -X POST http://127.0.0.1:4566/_cloudemu/snapshot -T backup.json
```

The server can also keep save points in its memory. Save one, empty the server, and go back. The `aws` commands need the test credentials from [Connect your code](connect.md#aws):

```sh
aws --endpoint-url http://127.0.0.1:4566 s3 mb s3://demo
curl -X POST http://127.0.0.1:4566/_cloudemu/snapshot/before
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
curl -X POST http://127.0.0.1:4566/_cloudemu/snapshot/before/rewind
aws --endpoint-url http://127.0.0.1:4566 s3 ls # demo is there again
```

You can also copy, list and delete them:

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/snapshot/before/fork/copy
curl http://127.0.0.1:4566/_cloudemu/snapshot/
curl -X DELETE http://127.0.0.1:4566/_cloudemu/snapshot/before
```

These save points are gone when the server stops. The ones of `cloudemu snapshot save` are files and stay.

## Run real databases, functions and containers

Normally a Postgres you create in RDS has no port to connect to, and a Lambda answers with its own input. With the `:engines` image they are real:

```sh
docker run --rm -p 4566-4570:4566-4570 ghcr.io/stackshy/cloudemu:engines \
  --host 0.0.0.0 --functions=subprocess --cache=redis
```

Upload a Python or Node function, invoke it, and the answer comes from your code.

- `--functions=subprocess` runs the code of Lambda, Azure Functions and Cloud Functions.
- `--db=postgres` starts a Postgres behind your databases.
- `--cache=redis` starts a Redis behind your caches.
- `--storage=localfs` with `--storage-dir <folder>` keeps objects as files on your disk.
- `--db=mysql`, `--containers=docker` and `--compute=docker` need your Docker as well: add `-v /var/run/docker.sock:/var/run/docker.sock`.

A saved state remembers the database, but not the rows in it. After a restart it's there again, and empty.

To reach the Postgres and Redis from your own programs, publish their ports too:

```sh
docker run --rm -p 4566:4566 -p 127.0.0.1:5432:5432 -p 127.0.0.1:6379:6379 \
  -e CLOUDEMU_DB=postgres -e CLOUDEMU_CACHE=redis ghcr.io/stackshy/cloudemu:engines
```

Create the database or cache as usual, ask for its endpoint and connect with the user and password you chose. The first cache gets port 6379, the next one 6380.

Keep the `127.0.0.1:` in front of the ports. A cache without a password lets in everyone who can reach it. A Postgres without a password can't be reached through a published Docker port, so set one.
