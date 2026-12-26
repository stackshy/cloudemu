set +e +o pipefail
export GOLANGCI_LINT_CACHE=/tmp/gl
go build ./... || exit 1
golangci-lint run --timeout=40m --new-from-rev=origin/development ./... || rc=1
go vet ./server/... ./providers/... ./internal/... ./cmd/... . || rc=1
go test -count=1 -timeout=30m ./server/azure/... ./server/wire/... ./server/gcp/... ./internal/interceptgen/... ./providers/oci/... ./persist ./compat/... > /tmp/u.log 2>&1 || rc=1
grep -c '^ok' /tmp/u.log; grep -v '^ok\|no test files' /tmp/u.log | cut -c1-300 | head -100
CLOUDEMU_RATCHET_BASE=origin/arch/pr2 go test -count=1 ./internal/archguard/... 2>&1 | cut -c1-300
echo DEV; CLOUDEMU_RATCHET_BASE=origin/development go test -count=1 -run Ratchet ./internal/archguard 2>&1 | cut -c1-330 | grep "ratchet_test"
exit ${rc:-0}
