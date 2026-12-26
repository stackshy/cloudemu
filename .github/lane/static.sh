go build ./...
go vet ./cmd/cloudemu
golangci-lint run --timeout=9m --new-from-rev=126bc1ac3 ./cmd/cloudemu
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
CLOUDEMU_RATCHET_BASE=e1bead4e9 go test -count=1 ./persist
test -z "$(gofmt -l cmd)"
