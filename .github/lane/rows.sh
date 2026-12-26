go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_HEAVY=1 CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=2 -timeout 30m -run "TestEKSClusterAndDataPlaneOneInstant|TestPersistConsistency/P10|TestServeScale/J09|TestRGDeleteNeverSnapshotsDeleting|TestPersistRestartPolicy/P08b" ./cmd/cloudemu
CLOUDEMU_HEAVY=1 CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -timeout 30m -run "TestSnapshotNeverHoldsChildWithoutParent" ./cmd/cloudemu
