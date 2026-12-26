set -e
git worktree add -q /tmp/t08 8636588ef
cd /tmp/t08
sed -i '/fxamacker\/cbor\/v2"$/d' cmd/cloudemu/wire_errors_test.go
go vet . ./cmd/cloudemu
go test -count=1 -v -run 'TestLibraryLatency|TestLibraryFeatures' .
go build -o /tmp/cloudemu08 ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu08 go test -count=1 -v -run 'TestServeLatency' ./cmd/cloudemu
cd -
go generate ./...
git diff --exit-code
go run ./internal/compatgen
git diff --exit-code docs/compat
