go build ./...
go test -count=1 -run ^$ -bench BenchmarkPauseDuration -benchtime 1000x ./server/serverkit
go test -race -count=1 -run 'TestTakeCapture|TestBusyWriter|TestSnapshotIsOneInstant|TestFreezeWatchdog' ./server/serverkit
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
go test -count=1 ./cmd/cloudemu -run 'Snapshot|Persist|CLI'
