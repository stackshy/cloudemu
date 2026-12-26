go generate ./...
go run ./internal/compatgen
go test ./internal/archguard/... -run "TestGuardDriver" -update >/dev/null 2>&1 || true
git status --short | head -40
echo ==PATCH
git diff docs internal/archguard/testdata
