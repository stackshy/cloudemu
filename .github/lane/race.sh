go test -race -count=1 -run 'TestTakeCapture|TestBusyWriter|TestSnapshotIsOneInstant|TestFreezeWatchdog' ./server/serverkit
go test -race -count=1 -run TestFreeze ./internal/memstore ./persist
go test -race -count=1 ./providers/kubernetes
go build -race -o /tmp/cloudemu-race ./cmd/cloudemu
CLOUDEMU_HEAVY=1 CLOUDEMU_SERVE_RACE=1 CLOUDEMU_BIN=/tmp/cloudemu-race go test -v -count=1 -timeout 20m -run TestCaptureUnderLoadRace ./cmd/cloudemu
