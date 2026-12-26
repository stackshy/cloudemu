go test -count=1 ./internal/memstore ./services/database/... ./services/messagequeue/... ./providers/azure/cosmosdb ./server/azure/cosmosdb ./server/azure ./providers/gcp/pubsub ./server/gcp/pubsub ./providers/azure ./providers/gcp ./server/gcp ./internal/servetest
go test -count=1 ./internal/archguard/... ./persist
CLOUDEMU_RATCHET_BASE=4552bab0b go test -count=1 -run 'Ratchet|OnlyGrow|OnlyShrink' ./internal/archguard
go test -race -count=1 ./internal/memstore ./providers/azure/cosmosdb ./server/azure/cosmosdb ./providers/gcp/pubsub ./server/gcp/pubsub
