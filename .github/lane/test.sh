go test -count=1 -run Operation ./providers/azure ./providers/azure/resourcegroups ./providers/azure/managedcassandra ./providers/azure/virtualmachines ./providers/azure/armdeployments
go test -count=1 ./server/azure -run TestAzureAsyncHeaderGoldens -update-async-headers
cat server/azure/testdata/async_headers.golden
go test -count=1 ./server/azure/... ./providers/azure/...
