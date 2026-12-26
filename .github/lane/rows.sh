go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m ./cmd/cloudemu -run 'TestServeInject/azure|TestServeStateRoundTrip/[^/]*/azure/deployments|TestGoldenStateRestores'
cd contrib/terraform && go test -count=1 -timeout 30m -v . -run 'TestTerraformLifecycle/(azure-deployment|core-services)'
