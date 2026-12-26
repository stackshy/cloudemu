go build -o /tmp/cloudemu ./cmd/cloudemu
cd contrib/terraform && go test -count=1 -run "TestGuardEveryFixtureRuns|TestEveryFixtureRunsCatches" . && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout 25m -run "TestTerraformLifecycle/azure-eventgrid" .
