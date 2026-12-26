go build -race -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_SERVE_RACE=1 go test -count=1 -v -run "TestServeWorkers/.*push-after-reset" ./cmd/cloudemu
