golangci-lint run --timeout=9m --new-from-rev=5863b33b7 ./providers/kubernetes ./server/kubernetes ./server/serverkit
go -C contrib/terraform vet ./...
go test -race -count=1 ./providers/kubernetes ./server/kubernetes
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
