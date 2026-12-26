go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 30m ./cmd/cloudemu -run 'TestServeStateRoundTrip|TestGoldenStateRestores'
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 30m -run 'Lifecycle.*/(oci-core|gcp-filestore)' -v . | grep -v '^=== ' | tail -60
