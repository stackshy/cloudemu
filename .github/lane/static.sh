rc=0
go build ./... || rc=1
go vet ./... || rc=1
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./services/secrets/... ./providers/oci/... ./server/oci/... ./providers/azure/ ./providers/azure/tablestorage/... ./server/azure/tablestorage/... ./cmd/cloudemu/... ./internal/servetest/... ./persist/... || rc=1
go generate ./... || rc=1
go run ./internal/compatgen; c=$?; echo "compatgen exit $c"; [ $c = 0 ] || rc=1
git status --short; git diff --stat | tail -5; git diff --quiet || { echo "GENERATED FILES DIFFER"; rc=1; }
exit $rc
