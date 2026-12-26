go test -count=1 ./internal/archguard/... ./persist -run TestGuard
go generate ./...
git diff --exit-code --stat
go test -count=1 -timeout 20m ./cmd/cloudemu
