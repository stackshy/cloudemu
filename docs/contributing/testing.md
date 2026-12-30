# Testing like a real user

A unit test that calls our own code can pass while the real SDK fails. So CloudEmu is also tested the way people use it: with real SDKs, real CLIs and real Terraform, against the `cloudemu serve` binary and the Docker image.

This page is for you if you write such a test, or if one of them failed. To run a single one, build the binary first. Otherwise every run builds it again:

```bash
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestServeStateRoundTrip//aws/s3/bucket' ./cmd/cloudemu
```

The other commands are in [CONTRIBUTING.md](../../CONTRIBUTING.md#run-the-real-user-suite), and all the settings are [at the end](#settings).

## Where they are

The SDK and CLI tests are in `cmd/cloudemu/<feature>_test.go`, and so are the ones that save and restore. The Terraform tests are in `contrib/terraform`. Two packages help them: `internal/servetest` starts and stops the servers, and `internal/sdkconfig` has ready-made SDK clients.

A test calls `servetest.Start` and gets a running server. Everything stays on 127.0.0.1. The server gets a temporary home directory and nothing from your shell but `PATH`. CLI tests use fake credentials, their own config folders and a proxy that does not exist, so a mistake cannot reach a real cloud. The tests run on Linux and macOS.

## Names and legs

A test case, or row, is named `<cloud>/<service>/<resource>`, for example `aws/s3/bucket`. Rows that belong to no cloud start with `serve/`, `cli/` or `library/`. A name is used once. The empty part between the two slashes in the command at the top stands for the mode, so that one row runs in every mode.

CI splits the tests into five legs that run side by side: `aws`, `aws-state`, `azure`, `gcp` and `other`. The name of the row picks the leg. `aws-state` holds the AWS state rows, which take the longest. OCI, Kubernetes, OpenShift and tests that use several clouds go to `other`. If the name does not say it, pass `servetest.WithLeg`.

Skip a test only through `servetest`, for example with `RequireTool` or `SkipInShort`. A plain `t.Skip` fails CI, because nobody would notice that the test no longer runs. The modules in `contrib/` that people install can't use `servetest`, so their tests fail when something is missing.

## Saving and restoring

If a service has state, a row proves that the state survives. The test creates the resource, reads it, saves and restores, and reads it again. Both reads must be the same. The first read must also match the row's `Want`, so a field that is always wrong does not slip through.

There are several ways to save and restore, and each one is a mode:

- `admin-restore` downloads the snapshot, resets and uploads it.
- `rewind` saves a named state, resets and rewinds.
- `cross-process-restore` runs `cloudemu snapshot save`, starts a new server and runs `cloudemu snapshot load`.
- `graceful` stops a server with `--persist` and starts it again.
- `crash` kills a server with `--persist` and starts it again.
- `volume` removes the container and starts a new one on the same volume. This one is for Docker only.

On the binary, every row runs in the first five. On the image, a pull request runs `admin-restore`, `crash` and `volume`, and the nightly run does all of them.

## Terraform

Each directory in `contrib/terraform/fixtures` goes through a whole life with real OpenTofu:

1. `init` installs the provider. This is the only step that may use the internet.
2. `apply` creates the resources.
3. `plan` finds nothing left to change.
4. `update` changes the resources in place, with a new `tag_value`.
5. `plan-after-update` finds nothing left to change.
6. `import` forgets every resource and imports it again.
7. `snapshot-restore` finds nothing to change after a snapshot, a reset and a restore.
8. `persist-restart` finds nothing to change after a restart with `--persist`.
9. `destroy` deletes everything.
10. `import-missing` checks that a deleted resource can't be imported.

A fixture stops at its first failure. Every fixture has a variable `tag_value` and uses it on at least one resource. The AWS fixtures run twice: against the handler inside the test process, and against `cloudemu serve`. The two save and restore steps need `serve`.

The clouds differ in how Terraform finds CloudEmu:

- **Azure** gets the address as `metadata_host`, the certificate in `SSL_CERT_FILE`, and a proxy for the vault hosts it calls directly. Go on macOS ignores `SSL_CERT_FILE`, so these fixtures run only on Linux.
- **GCP** needs a `*_custom_endpoint` in the fixture for every API it uses.
- **Kubernetes** gets the address, the certificate and a token of an EKS cluster that the test creates.
- **OCI** signs with a generated key and finds the server through `CLIENT_HOST_OVERRIDES`.

## Known gaps

Sometimes you know that a case fails and cannot fix it yet. Mark it instead of leaving it out:

```go
Gap: &servetest.Gap{Issues: []string{"B1"}, Symptom: `status 500`}
```

The ids come from the [open issues](../../internal/archguard/RULES.md#open-architecture-issues) or the [deferrals](../../internal/archguard/RULES.md#deferrals). `Symptom` is a regular expression for the failure you expect. The row passes as long as it fails that way. When it fails differently, or starts to pass, the test goes red. So whoever fixes the bug also removes the gap.

## Docker

With `CLOUDEMU_IMAGE` set, the same tests run against a container. Its ports are published on 127.0.0.1, and its files are in a temporary directory on your machine. The containers have a label, and cleanup removes only the ones the test started.

The `docker run` commands in our docs are tested too. When you add or change one, update `cmd/cloudemu/testdata/docker_commands.txt`. CI starts each command and checks that every port it publishes answers.

The image with the real engines has its own start script, so it runs the saving, restoring and `--enforce-auth` rows as well. `contrib/server/smoke-engines.sh` checks that it really runs Postgres: it creates a database through the AWS CLI and queries it with `psql`.

## Databricks and Kusto

These two use a host name per workspace or cluster, such as `adb-<id>.<n>.azuredatabricks.net` or `<cluster>.<region>.kusto.windows.net`. The clients in `internal/sdkconfig` connect to the local Azure port and keep that name. To do the same in your app, point the name at 127.0.0.1 in your hosts file and use the Azure port.

A Kusto cluster and its database must exist before you query them. A client that uses 127.0.0.1 directly gets a default cluster that has every database.

## What CI runs

A pull request has to pass five checks: Test, Real-user (Docker), Contrib (terraform), Lint and Format. The branch rules on GitHub know them by name, so don't rename them. The Test check also waits for the other jobs, such as Build, Race, Checks and the contrib modules.

A pull request runs what its change is likely to break, so you get an answer fast:

- One to three services changed: their tests, the packages that import them, their rows on the binary, the race detector on the changed packages, and every guard. The lists in `internal/archguard/testdata` that you extend along the way do not count as something shared.
- Something shared changed, such as `internal/memstore`, a provider factory or the driver interface of many services: every test built from it, every row on the binary for the clouds it reaches, the race detector on the changed packages, and a compile of every contrib module that is built on it.
- Only text or one contrib module changed: the tests that read it, or the job of the module, and the guards.
- `go.mod`, a Dockerfile, `ci.yml` or the selection itself changed: every test and every module, with one Terraform leg and one leg on the image.

The slow jobs run only when you change exactly what they test. The Terraform legs run for a change in `contrib/terraform`, and for an edited fixture only its own rows. The image runs for the modules it is built from and for a documented `docker run` command. A contrib module runs when it changed, and the compat matrix when its tests or pages changed. A change of the code of the CLI is also type-checked for every platform we release for, because a file without a build tag can call something that Windows does not have. The builds for each platform run in the full runs and before a release. If you change a service that has a Terraform fixture, run that fixture on your machine before you ask for a review.

The summary of the Detect changes job says which of these it is and what was left out. When CI cannot tell, it treats the change as shared.

The merge queue tests the commit that will land, which also has the changes that were merged before yours. It looks for the green run of your pull request on the same commit, and runs again only what the changes merged since then can have broken, with the build and the guards. Lint runs again when Go code was merged since, because two changes can each remove one caller of a function. After a change of `go.mod`, a Dockerfile, `ci.yml` or the selection the queue runs every job with every leg. When it finds no such run, it runs all that your pull request ran. So a pull request can be green and still turn red in the queue. It leaves the queue, you fix it, and you add it again.

Twice a day, at 03:00 and 15:00 UTC, everything runs on `development`. That covers what the pull requests and the queue left out. When it is red, the job "Missed by the selection" names the merges that had left the red tests out.

After that nothing runs twice. A push to `development` that came through the queue runs the guards, and saves the caches when no run did that in the last two hours. When a pull request was merged by hand after a green run, the push also runs what the changes merged since that run can have broken. A pull request that changes `go.mod`, a Dockerfile, `ci.yml` or the selection is no proof of itself, so everything runs on that push. A release, the pull request from `development` to `master`, adds the whole tree with `-race`. If there is no green run of exactly these files, everything runs again.

CI builds the binary and the image once. Each leg has two jobs: one runs its rows on the binary as soon as that is built, the other runs them on the image.

CI also knows which rows have to run. The lists are in `internal/servetest/runcheck/rows`, one per job and leg. A row that is missing, skipped or not on the list fails the job. When you add a row, the job prints the lines to add. For a lot of rows, download the results of the run and let the tool write them:

```bash
gh run download <run id> -D results
go run ./internal/servetest/runcheck -update results
```

A row cannot be dropped from a list to get green. See [test removals](../../internal/archguard/RULES.md#owner-approved-test-removals).

Every night, and when you start the workflow by hand, CI also runs the large sizes, every mode on the image, the load tests on a server with the race detector, and the whole tree with `-race`. On a pull request the race detector runs on the packages you changed, and on a small fixed set when you change the shared stores, locks or workers.

## Settings

All of them are optional.

What to test:

- `CLOUDEMU_BIN` is the binary to use. Without it the tests build one.
- `CLOUDEMU_IMAGE` runs the tests against this Docker image. CLI commands on your machine still use `CLOUDEMU_BIN`.
- `CLOUDEMU_ENGINES_IMAGE` is the image with the real engines, for the tests that need it.
- `CLOUDEMU_LEG` runs one part only: `aws`, `azure`, `gcp` or `other`.
- `CLOUDEMU_TF_LEG` does the same for Terraform: `aws`, `azure`, `gcp`, `k8s` or `oci`. Add `-inprocess` or `-serve` to run one backend.

How much to test:

- `CLOUDEMU_HEAVY=1` also runs the heavy tests.
- `CLOUDEMU_SCALE=1` uses the large sizes in the scale tests.
- `CLOUDEMU_DOCKER_MODES=all` runs every save and restore mode on the image. By default it runs three.
- `CLOUDEMU_SERVE_RACE=1` builds the server with the race detector.
- `CLOUDEMU_SERVE=guards` starts only the servers that the guard tests need. The Test job in CI uses it.

Your machine:

- `CLOUDEMU_PORT_BASE` and `CLOUDEMU_PORT_COUNT` give the tests a fixed range of ports.
- `CLOUDEMU_REQUIRE_TOOLS` fails when one of these tools is missing instead of skipping: `docker,aws,kubectl,az,gcloud,tofu`.
