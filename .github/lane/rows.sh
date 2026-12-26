go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 30m ./cmd/cloudemu
go generate ./...
git status --short docs services providers server | head -30
git diff --exit-code -- docs/coverage
go run ./internal/compatgen
git diff --exit-code -- docs/compat
CLOUDEMU_RATCHET_BASE=ad879a65f go test -count=1 ./internal/archguard/... ./persist -run TestGuard
