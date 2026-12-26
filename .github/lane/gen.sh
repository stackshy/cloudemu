set -e
go generate ./...
git status --short
test -z "$(git status --short)"
go run ./internal/compatgen
test -z "$(git status --short docs)"
