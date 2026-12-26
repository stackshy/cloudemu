go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -timeout 20m -run "TestPersistRestartPolicy/P08b|TestPersistConsistency/P10|TestServeScale/J09|TestRGDeleteNeverSnapshotsDeleting" ./cmd/cloudemu
