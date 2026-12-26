rc=0
for sha in 315b71d46 b99757fb6; do
  git worktree add -f /tmp/w$sha $sha >/dev/null 2>&1 || exit 1
  cd /tmp/w$sha; go build ./... || rc=1
  go vet ./providers/gcp/... ./server/gcp/... ./server/wire/gcprest ./cmd/cloudemu ./compat/gcp . || rc=1
  go test -count=1 ./internal/archguard/... ./persist ./server/gcp ./providers/gcp ./compat/gcp > /tmp/o 2>&1 || { rc=1; grep -v '^ok' /tmp/o | cut -c1-300 | head -30; }
  echo "$sha rc $rc"; cd - >/dev/null
done
exit $rc
