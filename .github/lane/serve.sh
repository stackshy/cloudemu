go build -race -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_SERVE_RACE=1 go test -count=1 -v -run 'Test.*/azure/eventgrid' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestGoldenStateRestores|TestGuardStateRowsCoverSnapshotKeys' ./cmd/cloudemu
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout 25m -run 'TestTerraformLifecycle/azure-eventgrid' .
