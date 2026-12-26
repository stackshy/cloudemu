go vet ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp/(cloudrun|operation)/(list-operations|cancel-delete)" ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestGuardStateRowsCoverSnapshotKeys/gcp" ./cmd/cloudemu
