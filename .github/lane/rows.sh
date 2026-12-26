go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeStateRoundTrip/gcp/operation/memorystore|TestGuardStateRows'
