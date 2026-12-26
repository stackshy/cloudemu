set +e; rc=0
go build ./... || rc=1
go vet ./... || rc=1
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./providers/gcp/... ./server/gcp/... ./server/wire/... ./services/kms/... ./services/resourceiam/... ./services/resourcemanager/... ./internal/... ./persist || rc=1
test -z "$(gofmt -l providers/gcp server/gcp server/wire services internal persist)" || rc=1
go generate ./... || rc=1
git status --short -- docs internal providers services server | grep -v '^A' | head -20
git diff --exit-code --stat || rc=1
exit $rc
