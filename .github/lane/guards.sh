go test -count=1 ./internal/archguard/... ./persist
go test -count=1 -run "TestGolden|TestGuard" ./cmd/cloudemu
go run ./internal/compatgen
go generate ./...
git diff --exit-code --stat
