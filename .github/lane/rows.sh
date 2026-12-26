go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestServeWorkers|TestServeLiveTail|TestServeStateRoundTrip//aws' ./cmd/cloudemu
