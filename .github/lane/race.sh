go test -race -count=1 ./providers/azure/armdeployments ./server/azure/deployments
golangci-lint run --timeout=9m --new-from-rev=5863b33b7 ./providers/azure/... ./server/azure/... ./services/... ./cmd/cloudemu/... .
