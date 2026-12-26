go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout=40m -run '^TestServeStateRoundTrip$|^TestGoldenStateRestores$|^TestGuard' ./cmd/cloudemu
