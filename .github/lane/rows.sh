go build -race -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_SERVE_RACE=1 go test -count=1 -v -run "TestServeWorkers" ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp/pubsub" ./cmd/cloudemu
cd contrib/terraform && go test -count=1 -v -run "TestTerraformLifecycle/gcp-pubsub" .
