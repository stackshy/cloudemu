set -e
go generate ./...
git status --short | head -40
test -z "$(git status --porcelain)"
go run ./internal/compatgen
test -z "$(git status --porcelain)"
