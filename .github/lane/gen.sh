ROWS='TestServeContainers/azure|TestGoldenState'
set +e
sed -i 's/Inject(ctx, servetest.Fault{/Inject(ctx, \&servetest.Fault{/' cmd/cloudemu/cli_test.go cmd/cloudemu/wire_errors_test.go
go run ./internal/clonegen; go run ./internal/interceptgen; go run ./internal/coveragegen
echo "=== BUILD"; go build ./... 2>&1 | head -80
go build -o /tmp/ce ./cmd/cloudemu; export CLOUDEMU_BIN=/tmp/ce
echo "=== VET"; go vet ./server/azure/... ./providers/azure/... ./cmd/cloudemu ./persist . 2>&1 | grep -v '^#' | head -80
echo "=== GOLD"
go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu -update 2>&1 | tail -15
go test -count=1 -run TestGuardFormatBump ./persist -update 2>&1 | tail -15
go test -count=1 -run TestGuardSnapshotKeys ./persist -update 2>&1 | tail -15
echo "=== ARCH"
go test -count=1 ./internal/archguard/... ./persist 2>&1 | grep -E '^(ok|FAIL|---|panic)|^ +[a-z_]+_test.go|^ +--- FAIL' | cut -c1-300 | head -60
echo "=== ROWS"
go test -count=1 -v -run "$ROWS" ./cmd/cloudemu 2>&1 | grep -E '^ *--- |^(ok|FAIL|panic)|_test.go:' | cut -c1-400 | head -80
echo "=== DIFF"; git checkout -- cmd/cloudemu/cli_test.go cmd/cloudemu/wire_errors_test.go; git add -A -N . ; git diff --binary HEAD -- '*_gen.go' docs/coverage '*.golden' '*golden*.json' | gzip -9 | base64 -w 120
echo "=== END"
