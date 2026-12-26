go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeStateRoundTrip/.*/azure/cosmosdb/(ttl|etag)' ./cmd/cloudemu
go test -count=1 -run 'TestGuard|TestGoldenStateRestores' ./cmd/cloudemu
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestTerraformLifecycle/azure-cosmosdb' .
