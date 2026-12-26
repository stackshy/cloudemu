go test ./internal/archguard/... 2>&1 | grep -v "^ok" | cut -c1-600 | head -200
go build -o /tmp/ce ./cmd/cloudemu && CLOUDEMU_BIN=/tmp/ce go test -count=1 -run "TestGoldenStateRestores" ./cmd/cloudemu -update
go test -count=1 ./persist -run "TestGuardFormatBump" -update
go test -count=1 ./persist -run "TestGuardSnapshotKeys" -update
git diff persist
go test -count=1 ./persist
go test -count=1 -run "TestLibraryOperations" .
