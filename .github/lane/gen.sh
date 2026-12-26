set -e
go generate ./...
go run ./internal/compatgen
echo "compatgen exit $?"
git status --short
git diff --exit-code --stat -- . ':!.github'
test -z "$(git ls-files --others --exclude-standard)"
