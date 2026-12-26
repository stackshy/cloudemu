go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestServeStateRoundTrip/.*/gcp/' ./cmd/cloudemu
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout 30m -run 'TestTerraformLifecycle/(gcp-(core|compute|firestore|project|filestore|lro-services|servicenetworking))' .
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestCLIRestart/gcloud' ./cmd/cloudemu
