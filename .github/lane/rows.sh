go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 30m ./cmd/cloudemu
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
golangci-lint run --timeout=9m --new-from-rev=ad879a65f995848222e9a30adcc64b5a57043033 ./server/... ./internal/servetest/... ./cmd/...
