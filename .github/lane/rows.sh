go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -timeout 20m -run "TestPersistRestartPolicy|TestPersistConsistency/P10|TestServeScale/J09|TestRGDeleteNeverSnapshotsDeleting|TestLatencyDoesNotBlockSnapshot|TestLongRequestsDoNotBlockSnapshot|TestWritesDuringGetAreSaved|TestCLISnapshot" ./cmd/cloudemu
CLOUDEMU_HEAVY=1 CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -timeout 20m -run "TestEKSClusterAndDataPlaneOneInstant|TestSnapshotNeverHoldsChildWithoutParent" ./cmd/cloudemu
