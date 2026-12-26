go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeScale/^(J01|J04-blob|J04-gcs)$|TestServeMetrics/serve/gcp-' ./cmd/cloudemu
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./cmd/cloudemu
