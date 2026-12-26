set -e
go build ./providers/... ./server/... ./cmd/... >/dev/null
for c in 143f95a13:compute,compute-zone 193c4e3db:firestore-admin,name-not-reused-firestore c4bc18103:sql,name-not-reused-sql; do
  sha=${c%%:*}; rows=$(echo ${c##*:} | tr , '|')
  git worktree add -f /tmp/w$sha $sha >/dev/null
  (cd /tmp/w$sha && go build -o /tmp/old$sha ./cmd/cloudemu && go vet ./cmd/cloudemu . &&
   CLOUDEMU_BIN=/tmp/old$sha go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp/operation/($rows)\$" ./cmd/cloudemu 2>&1 | grep -E "^ *--- |gap|FAIL|^ok" | cut -c1-220 | tail -40)
done
for sha in d58755fa4 d74ebda9a; do
  git worktree add -f /tmp/w$sha $sha >/dev/null
  (cd /tmp/w$sha && go build ./... && go vet ./providers/gcp/... ./server/gcp/... ./server/wire/gcprest . && go test -count=1 ./internal/archguard/... ./persist -run TestGuard 2>&1 | grep -v '^ok' | cut -c1-300 | head -30)
done
