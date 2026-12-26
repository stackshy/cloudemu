go generate ./...
go run ./internal/clonegen
go run ./internal/compatgen
git diff --exit-code --stat
