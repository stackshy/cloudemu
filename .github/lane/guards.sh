go test -count=1 ./internal/archguard/... ./persist
go test -count=1 -run 'TestGolden|TestGuard' ./cmd/cloudemu
go test -count=1 ./providers/gcp/... ./server/gcp/... ./server/wire/gcprest/... ./internal/computeop/... ./services/database/... ./services/relationaldb/... ./internal/servetest/...
go test -count=1 .
go run ./internal/compatgen
go generate ./...
git diff --exit-code --stat
