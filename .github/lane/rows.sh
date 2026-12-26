go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestPersistRestorePolicy|TestPersistRestartPolicy/P06' ./cmd/cloudemu
