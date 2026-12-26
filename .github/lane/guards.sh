CLOUDEMU_RATCHET_BASE=cfe9618c5d3fae44dfe4ddb1f8ad3d8f18f1cf2a go test -count=1 ./internal/archguard/... ./internal/interceptgen/... ./internal/coveragegen/...
go test -count=1 ./persist -run TestGuard
go generate ./... && git status --short && test -z "$(git status --porcelain docs providers services)"
go run ./internal/compatgen
test -z "$(git status --porcelain docs)"
