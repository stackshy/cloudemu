go generate ./...
git diff --exit-code --stat -- . :!.github
go run ./internal/compatgen
git diff --exit-code --stat -- . :!.github
