go test -count=1 -run Operation ./providers/azure
go vet ./cmd/cloudemu ./server/azure/... ./providers/azure/...
go test -count=1 -run 'TestAzureSDKPollers|TestAzureAsyncHeaderGoldens' ./server/azure
go test -count=1 -run TestGuard ./internal/archguard ./persist
golangci-lint run --timeout=9m --new-from-rev=8bcd1df035180c2cb4ba60950a081b58623c63e2 ./providers/azure/... ./server/azure ./server/azure/deployments ./services/... ./features/intercept/... ./internal/interceptgen ./internal/idgen ./cmd/cloudemu
