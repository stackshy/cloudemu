go vet ./services/synapse/... ./providers/azure/synapse ./server/azure/synapse ./cmd/cloudemu
go test -race -count=1 ./services/synapse/... ./providers/azure/synapse ./server/azure/synapse
