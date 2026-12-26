go generate ./...
git status --short
test -z "$(git status --short | grep -v '^??')"
go run ./internal/compatgen
test -z "$(git status --short docs)"
