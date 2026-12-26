set +e
sed -i 's/Inject(ctx, servetest.Fault{/Inject(ctx, \&servetest.Fault{/; s/fault := servetest.Fault{/fault := \&servetest.Fault{/' cmd/cloudemu/cli_test.go cmd/cloudemu/wire_errors_test.go
go build -o /tmp/ce ./cmd/cloudemu; export CLOUDEMU_BIN=/tmp/ce
go vet ./cmd/cloudemu
echo "=== ROWS"
go test -count=1 -timeout 25m -v -run 'TestServeContainers|TestGoldenState|TestServeStateRoundTrip//azure|TestCLI/CL4|TestServeOperations' ./cmd/cloudemu > /tmp/rows.log 2>&1; echo "rows exit $?"
grep -cE '^ *--- PASS' /tmp/rows.log; grep -E '^ *--- (FAIL|SKIP)|^(ok|FAIL|panic)|known gap' /tmp/rows.log | cut -c1-300 | head -50
grep -E "rg-list" /tmp/rows.log | head
echo "=== RACE"
go test -race -count=1 ./internal/containers ./providers/azure/resourcegroups ./server/azure/resourcegroups
echo "=== TF"
cd contrib/terraform && TF_LEG=azure go test -count=1 -timeout 25m -v -run 'TestTerraformLifecycle' . > /tmp/tf.log 2>&1; echo "tf exit $?"
grep -E '^ *--- |^(ok|FAIL|panic)' /tmp/tf.log | cut -c1-200 | tail -40
