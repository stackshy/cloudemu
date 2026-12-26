go vet ./services/synapse/... ./providers/azure/synapse/... ./server/azure/synapse/... ./cmd/cloudemu
golangci-lint run --timeout=9m --new-from-rev=126bc1ac3 ./services/synapse/... ./providers/azure/synapse/... ./server/azure/synapse/... ./cmd/cloudemu/...
(cd contrib/terraform && golangci-lint run --timeout=9m --new-from-rev=126bc1ac3 ./...)
go test -race -count=1 ./providers/azure/synapse
