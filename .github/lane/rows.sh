go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestPersist|TestRestoreEmptyDataPlaneSection|TestServeStateRoundTrip|TestSameBody|TestMetadataOnly|TestSnapshot|TestReset|TestLong' ./cmd/cloudemu
go run ./internal/compatgen
git status --porcelain docs/compat
