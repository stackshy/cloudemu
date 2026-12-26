go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeStateRoundTrip/gcp/operation ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeStateRoundTrip/oci ./cmd/cloudemu
