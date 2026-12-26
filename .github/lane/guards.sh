set +e
go run ./internal/clonegen; go run ./internal/interceptgen; go run ./internal/coveragegen
echo "=== STALE GENERATED"; git status --short | head
echo "=== BUILD"; go build ./... 2>&1 | head -60; echo "build exit $?"
echo "=== GOFMT"; gofmt -l providers/azure server/azure services internal cmd cloudemu_test.go
go run ./internal/compatgen > /tmp/cg.log 2>&1; echo "=== compatgen exit $?"; tail -3 /tmp/cg.log; git status --short docs | head
echo "=== GUARDS"
go test -count=1 ./internal/archguard/... ./internal/servetest/... ./persist 2>&1 | grep -E '^(ok|FAIL|---|panic)|^ +[a-z_]+_test.go|^ +--- FAIL' | cut -c1-330 | head -60
echo "=== LINT"
golangci-lint run --timeout=9m --new-from-rev=2a6220f32 ./providers/azure/... ./server/azure/... ./internal/... ./services/... ./cmd/cloudemu/... . 2>&1 | grep -E "\.go:|issues" | cut -c1-230 | head -60
