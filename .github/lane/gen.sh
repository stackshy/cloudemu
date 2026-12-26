go run ./internal/coveragegen
go run ./internal/interceptgen
git add -N docs providers && git diff --no-color docs providers
go test -count=1 ./internal/coveragegen/... ./internal/interceptgen/... ./internal/archguard/... ./providers/operations
golangci-lint run --timeout=9m --new-from-rev=HEAD ./internal/coveragegen ./internal/interceptgen
