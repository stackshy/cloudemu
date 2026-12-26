go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeScale/^(J01|J04-blob)$|TestServeMetrics/serve/azure-|TestServeStateRoundTrip//azure/monitor|^TestCLI$/^CL4$' ./cmd/cloudemu
