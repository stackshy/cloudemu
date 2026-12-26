go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeScale/^J0(1|4-blob|4-gcs)$|TestServeMetrics|TestServeStateRoundTrip//(gcp|azure)/monitor|^TestCLI$/^CL5$|TestServeTick' ./cmd/cloudemu
