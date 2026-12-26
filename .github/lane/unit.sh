go test -race -count=1 ./providers/azure/cosmosdb ./server/azure/cosmosdb
go test -count=1 ./internal/archguard/... ./internal/servetest
go test -count=1 -run TestGuard ./persist
go test -count=1 ./providers/azure ./server/azure ./server/azure/cosmosaccount
go test -count=1 -run 'TestLibraryStateRoundTrip/azure/cosmosdb' ./persist
