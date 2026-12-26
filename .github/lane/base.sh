git worktree add -q /tmp/b e1bead4e9
cp internal/archguard/testdata/provider_import.txt /tmp/b/internal/archguard/testdata/provider_import.txt
cd /tmp/b
go test -count=1 -run '^TestGuardServerImportsNoProvider$' ./internal/archguard || echo RED-AS-EXPECTED
git checkout -q -- .
go test -count=1 -run '^TestErrorsGolden$' ./server/azure/... 2>&1 | grep '^FAIL.*cloudemu' || true
go test -count=1 ./persist ./internal/coveragegen 2>&1 | grep -E '^(ok|FAIL|---)' || true
go test -count=1 -run 'TestGoldenStateRestores|TestGuardStateRowsCoverSnapshotKeys' ./cmd/cloudemu 2>&1 | grep -E '^(ok|FAIL|---)' || true
