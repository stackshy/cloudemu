go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeWireErrors|TestServeInject|TestCLI$/CL[14]'
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout 40m -run 'TestTerraformLifecycle/^(basic|core-services|azure-core)$' .
