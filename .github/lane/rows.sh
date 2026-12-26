go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run "TestServeWireErrors|TestServeInject"
CLOUDEMU_BIN=/tmp/cloudemu go -C contrib/terraform test -count=1 -timeout 25m -v -run "TestTerraformLifecycle/^networking$|TestGuardEveryFixtureRuns" .
