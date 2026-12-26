set -e
go generate ./...
git status --porcelain | tee /tmp/gen.txt
test ! -s /tmp/gen.txt
go run ./internal/compatgen
git status --porcelain | tee /tmp/gen.txt
test ! -s /tmp/gen.txt
