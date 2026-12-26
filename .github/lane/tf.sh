set -euo pipefail
go build -o /tmp/cloudemu ./cmd/cloudemu
cd contrib/terraform
go vet ./...
export CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_REQUIRE_TOOLS=tofu CLOUDEMU_TF_LEG=azure TF_PLUGIN_CACHE_DIR=/tmp/tfcache
mkdir -p /tmp/tfcache
go test -count=1 -v -timeout 30m -run 'TestTerraformLifecycle/azure-synapse|TestGuard' ./...
