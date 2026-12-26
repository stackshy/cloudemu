go vet ./internal/lifecycle
go test -race -count=5 ./internal/lifecycle
go test -count=60 -run TestGuardRestoreHasNoSideEffects ./persist
go test -count=1 ./persist ./server/serverkit ./cmd/cloudemu
go test -race -count=1 ./providers/aws/cloudwatchlogs ./providers/aws/eventbridge ./providers/aws/lambda ./providers/aws/sfn ./providers/aws/sns ./providers/azure/eventgrid ./providers/kubernetes 
CLOUDEMU_RATCHET_BASE=$(git rev-parse origin/development) go test -count=1 -run '^TestGuardRatchetsOnlyShrink$' ./internal/archguard
