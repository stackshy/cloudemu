go test -count=1 -run TestErrorsGolden ./server/azure/monitor
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu
go generate ./...
git status --porcelain
git diff --exit-code --stat
