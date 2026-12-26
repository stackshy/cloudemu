go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeWireErrors|TestServeInject'
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestCLI/CL[12]'
cd contrib/terraform && go test -count=1 -v -timeout 20m . -run 'TestTerraformLifecycle/^cloudwatch-alarms$'
