go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run 'TestServeWireErrors/'
go test -count=1 ./cmd/cloudemu -run 'TestServeWireErrors/'
go generate ./...
git diff --exit-code
go run ./internal/compatgen
git diff --exit-code docs/compat
