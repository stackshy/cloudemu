go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestGoldenStateRestores|TestServeScale/^(J01|J04-blob|J04-gcs)$|TestServeMetrics|TestServeStateRoundTrip//(gcp|azure)/monitor|^TestCLI$/^(CL4|CL5)$' ./cmd/cloudemu
