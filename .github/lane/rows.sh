rc=0
go vet ./cmd/cloudemu ./internal/servetest || rc=1
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu
run() { local d=$1; shift; (cd "$d" && go test -count=1 -v -timeout 40m "$@") > /tmp/o.log 2>&1 || rc=1; grep -E '^ *--- |^(ok|FAIL|panic)|_test.go:|no tests' /tmp/o.log | tail -80; }
run . ./cmd/cloudemu -run 'TestServeStateRoundTrip/.*/azure/tablestorage/table'
run . ./cmd/cloudemu -run 'TestServeStateRoundTrip/.*/oci'
if which az; then run . ./cmd/cloudemu -run 'TestCLIRestart/az-table-entity'; else echo "NO AZ"; rc=1; fi
run contrib/terraform . -run 'TestTerraformLifecycle/azure-tablestorage'
exit $rc
