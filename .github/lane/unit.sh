go test -count=1 -run Operation ./providers/azure
go test -count=1 ./server/azure -v -run "TestAzureAsyncHeaderGoldens|TestAzureSDKPollers" -update-async-headers
cat server/azure/testdata/async_headers.golden
go test -count=1 -run Operation ./providers/azure/...
