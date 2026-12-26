CLOUDEMU_RATCHET_BASE=cfe9618c5d3fae44dfe4ddb1f8ad3d8f18f1cf2a go test -count=1 ./internal/archguard/...
go test -count=1 ./persist -run TestGuard
go test -race -count=1 ./providers/operations ./server/azure/operations ./providers/azure/resourcegroups ./server/azure/resourcegroups
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu
go generate ./... && git diff --stat && test -z "$(git status --porcelain docs providers services)"
go run ./internal/compatgen
git status --porcelain docs
