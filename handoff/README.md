# Handover of the fixes for #1975, #1980 and #1981

The PR branches are in the fork `Satyam-Trivedi-ZS/cloudemu`. The session that made these fixes could not attach the fork, so they are here as patches. **Nothing has been pushed to a PR branch yet.** This folder is not meant to be merged.

In a checkout of the fork, on the PR branch at its base commit:

```bash
git am 1975.patch
git rev-parse HEAD^{tree}   # must be the tree in the table
git push origin HEAD:<branch>   # a fast-forward; never force
```

| PR | Branch | Base (PR head) | Tree after the patch |
|---|---|---|---|
| #1975 | `fix/aws-resourceexplorer2-parity-1469` | `ba32aab05ba9c903bfd16399f421ed2ff895a306` | `de92ae70ba3e89ed0f48d2b44d5656d9292656cf` |
| #1980 | `fix/aws-backup-parity-1475` | `feabc30bc7577aec9884c2c8204953c0794522a2` | `2becc8a53cd6f3d43859d8ff6b7054b8e2e09c28` |
| #1981 | `fix/aws-opensearch-parity-1492` | `55ff0273702d5b69e220de96f230561556501556` | `a8ec8155fca5541d31fbb70e416b33b407c2077f` |

If a PR head has moved, apply with `git am -3` and test again. The review points below are from the reviews of 2026-12-30.

## #1975 Resource Explorer

- **Point 1 (blocking), a page leaves out entries after a delete:** `paginate` uses `pagination.SortedPage`. Views sort by ARN, indexes by Region, search results by score and then ARN. The test deletes each page before it asks for the next one.
- **Small, `LastReportedAt`:** a resource without a creation time gets the time of the search.
- **Small, `tag.key:env service:`:** now a `ValidationException`. This follows the reviewer's reading of the AWS query syntax page. It was **not** checked against AWS.
- **Small, `New`:** takes only the options again, as on `development`. `NewInRegistry(opts, reg)` is the form with a shared registry.

## #1980 Backup

- **Point 1 (blocking), encrypted RDS instance:** the job has `IsEncrypted`, and the recovery point also has `EncryptionKeyArn`. The test covers an instance and an Aurora cluster.
- **Small, DeleteRecoveryPoint of an EC2 backup:** a snapshot that another image uses stays, and the delete succeeds.
- **Not done, page token is a position:** the reviewer said this can be its own change.

## #1981 OpenSearch

- **Point 1 (blocking), many deletes block the domain:** expired deletes are dropped only when their number has doubled since the last time. The new field `sweepAt` is saved in the snapshot, because `TestGuardSnapshotCoverage` refuses a field that is not. The test counts the sweeps of 40,000 deletes; the times in the review were not measured again.
- **Small, not UTF-8:** index, update and bulk answer 400 and store nothing.
- **Small, `_mget` item:** an unsupported key, like `routing` or `stored_fields`, gets a 501.
- **Small, empty id from Go:** `UpdateDocument` and `DeleteDocument` answer `id is missing`.

## Checks

Go 1.27.5, golangci-lint 2.14.0 (CI installs 2.16.0). Each branch was tested at its base commit, not merged with `development`.

| Check | #1975 | #1980 | #1981 |
|---|---|---|---|
| `go build ./...` | pass | pass | pass |
| tests of the changed provider and server packages | pass | pass | pass |
| `internal/archguard` (all guards) | pass | pass | pass |
| `./persist`, `internal/librarytest`, `./providers/aws` | pass | pass | pass |
| lint of the new code, `./...` | 0 issues | 0 issues | 0 issues |
| `-race` | provider package: pass | not run | `searchcluster`: pass |

Not green or not run:

- The full `go test ./...`, Terraform, the real-user suites and the Docker image were **not** run. CI has to do that after the push.
- First runs that failed, and were fixed or run again: `persist` (#1975) and `librarytest` (#1980) were killed for lack of memory and passed on their own; lint found one long line in #1980; the snapshot guard refused `sweepAt` in #1981 before it was saved.
- `go generate ./...` changes 44 `clone_gen.go` files here on every branch, because `json.RawMessage` has a `Clone` method in Go 1.27. Those changes are left out. It changed no coverage and no interceptor file.

## No patch for #1978 and #1976

- **#1978** is red only on `TestGuardSnapshotCoverage`. The reviewer has to add a row to `internal/archguard/RULES.md` on `development` first. At 26c33b9e that row is not there. After it is, merge `development` and add this line, with tabs, to `internal/archguard/testdata/snapshot_coverage.txt`: `providers/aws/configservice.Mock.reads`, `transient`, `-`, `orders the inventory reads while they run`.
- **#1976** needs no code. The two CodeQL alerts are in `server/result_writer.go` and `server/serverkit/state_scope.go`, which the PR does not touch. The reviewer said they will look at them and approve after that.
