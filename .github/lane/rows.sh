go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp" ./cmd/cloudemu
go test -count=1 -run "TestGuardStateRowsCoverSnapshotKeys/gcp" ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go -C contrib/terraform test -count=1 -run "TestTerraformLifecycle/gcp-lro-services" .
