go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestPersist|TestRestoreEmptyDataPlaneSection|TestServeStateRoundTrip|TestSameBody|TestMetadataOnly|TestSnapshot|TestGolden|TestReset' ./cmd/cloudemu
cd contrib/server && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 .
