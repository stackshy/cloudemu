set -e
go build ./... 
for c in c0f9df8c9:compute,compute-zone 5232d9953:firestore-admin,name-not-reused-firestore fef3ab3c8:sql,name-not-reused-sql; do
  sha=${c%%:*}; rows=$(echo ${c##*:} | tr , '|')
  git worktree add -f /tmp/w$sha $sha >/dev/null 2>&1
  cd /tmp/w$sha; go build -o /tmp/old$sha ./cmd/cloudemu
  CLOUDEMU_BIN=/tmp/old$sha go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp/operation/($rows)\$" ./cmd/cloudemu > /tmp/o 2>&1 || { grep -E 'FAIL|_test.go' /tmp/o | head -20; exit 1; }
  grep -E "known gap" /tmp/o | cut -c1-200; tail -1 /tmp/o; cd - >/dev/null
done
rc=0
for sha in 14d4dc663 b99757fb6; do
  git worktree add -f /tmp/w$sha $sha >/dev/null 2>&1
  cd /tmp/w$sha; go build ./...; go vet ./providers/gcp/... ./server/gcp/... ./server/wire/gcprest ./cmd/cloudemu . 
  go test -count=1 ./internal/archguard/... ./persist ./server/gcp ./providers/gcp 2>&1 | grep -v '^ok\|no test files' | cut -c1-300 | head -30 > /tmp/o; cat /tmp/o; [ ! -s /tmp/o ] || rc=1
  cd - >/dev/null
done
exit $rc
