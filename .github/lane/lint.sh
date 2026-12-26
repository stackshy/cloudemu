golangci-lint run --max-same-issues=0 --max-issues-per-linter=0 --timeout=9m --new-from-rev=d55bdadeee0ff204a98736616c0cf178eb4e2c5a ./providers/gcp/... ./server/gcp/... ./server/wire/gcprest/... ./internal/... ./services/... ./cmd/... ./compat/... ./persist/... .
go run ./internal/interceptgen
git diff --exit-code --stat
go vet ./providers/gcp/vpc
go test -race -count=1 ./providers/gcp/vpc ./server/gcp/vpc
