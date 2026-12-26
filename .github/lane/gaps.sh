go vet ./server/serverkit ./persist ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_HEAVY=1 go test -count=1 -v -run "TestServeScale/(J08|J10)|TestCheckpointDoesNotCopyBodies|TestSnapshotSaveRejectsBundleWithoutEnd|TestSnapshotListReadsHeaderOnly" ./cmd/cloudemu
go test -count=1 ./persist ./server/serverkit
