go generate ./...; echo "generate $?"
go test -count=1 -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update; echo "update $?"
go run ./internal/compatgen; echo "compatgen $?"
git add -N services providers docs internal
echo @@DIFF
git --no-pager diff --no-color --binary | gzip -9 | base64 -w 200
echo @@ENDDIFF
git --no-pager diff --stat
git diff --exit-code --stat
set -euo pipefail
go build -o /tmp/cloudemu ./cmd/cloudemu
cd contrib/terraform
go vet ./...
export CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_REQUIRE_TOOLS=tofu CLOUDEMU_TF_LEG=azure TF_PLUGIN_CACHE_DIR=/tmp/tfcache
mkdir -p /tmp/tfcache
go test -count=1 -v -timeout 30m -run 'TestTerraformLifecycle/azure-synapse|TestGuard' ./...
