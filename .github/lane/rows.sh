go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run 'TestServeWireErrors/gcp/' -v
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu TF_LEG=gcp go test -count=1 -timeout 40m . -run 'TestTerraformLifecycle' -v
