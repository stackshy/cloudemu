go test -count=1 ./services/messagequeue/... ./providers/gcp/pubsub ./server/gcp/... ./persist ./providers/gcp
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
go test -race -count=1 ./providers/gcp/pubsub ./server/gcp/pubsub
