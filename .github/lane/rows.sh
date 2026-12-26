rc=0
go run ./internal/interceptgen
go vet ./cmd/cloudemu ./internal/servetest || rc=1
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -v -timeout 20m ./cmd/cloudemu -run 'TestServeStateRoundTrip/.*/azure/tablestorage/table' 2>&1 | tail -60; [ ${PIPESTATUS[0]} = 0 ] || rc=1
which az && { go test -count=1 -v -timeout 20m ./cmd/cloudemu -run 'TestCLIRestart/az-table-entity' 2>&1 | tail -60; [ ${PIPESTATUS[0]} = 0 ] || rc=1; }
cd contrib/terraform && { go test -count=1 -v -timeout 40m . -run 'TestTerraformLifecycle/azure-tablestorage' 2>&1 | tail -120; [ ${PIPESTATUS[0]} = 0 ] || rc=1; }
exit $rc
