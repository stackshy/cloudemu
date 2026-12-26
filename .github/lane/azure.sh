go test -count=1 ./server/azure/... ./providers/azure/keyvault
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
