go test -race -count=1 ./server/serverkit
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
