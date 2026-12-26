go build -o /tmp/cloudemu ./cmd/cloudemu
mkdir -p /tmp/tfcache && cd contrib/terraform && TF_PLUGIN_CACHE_DIR=/tmp/tfcache CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_TF_LEG=gcp go test -v -count=1 -timeout 40m -run 'TestTerraformLifecycle/^gcp-services$' .
mkdir -p /tmp/tfcache && cd contrib/terraform && TF_PLUGIN_CACHE_DIR=/tmp/tfcache CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_TF_LEG=azure go test -v -count=1 -timeout 40m -run 'TestTerraformLifecycle/^azure-containers-events$' .
