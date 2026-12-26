go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeStateRoundTrip/.*/gcp/pubsub' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeStateRoundTrip/.*/azure/cosmosdb' ./cmd/cloudemu
cd contrib/terraform && go test -v -count=1 -run 'TestTerraformLifecycle/azure-cosmosdb' .
