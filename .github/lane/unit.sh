go test -count=1 -run Operation ./providers/azure
go test -count=1 ./server/azure -v -run "TestAzureAsyncHeaderGoldens|TestAzureSDKPollers" -update-async-headers
cat server/azure/testdata/async_headers.golden
golangci-lint run --timeout=9m --new-from-rev=8bcd1df035180c2cb4ba60950a081b58623c63e2 ./providers/azure/... ./server/azure ./server/azure/deployments ./services/... ./cmd/cloudemu
