go vet ./internal/archguard
test -z "$(gofmt -l internal/archguard)"
CLOUDEMU_RATCHET_BASE=671cd02fa go test -count=1 ./internal/archguard/... ./internal/servetest
go test -count=1 ./persist -run TestGuard
go build ./...
golangci-lint run --timeout=9m --new-from-rev=671cd02fa ./internal/archguard/...
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.7 .github/workflows/ci.yml
