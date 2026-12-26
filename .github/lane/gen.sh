go generate ./...
git status --short
git diff --stat
go run ./internal/compatgen
git status --short docs
