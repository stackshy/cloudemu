set -e
go generate ./...
git status --short
go run ./internal/compatgen
echo "compatgen exit $?"
git status --short
git diff --exit-code -- . ':!.github'
test -z "$(git ls-files --others --exclude-standard)"
