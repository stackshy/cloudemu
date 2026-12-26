cd contrib/terraform && go test -count=1 -timeout 30m -v -run "TestTerraformLifecycle/gcp-lro-provider-only" .
git worktree add -q /tmp/base 4552bab0b786be07fd7ef5c1190feb8c0fae7277 && cp cmd/cloudemu/state_roundtrip_gcp_test.go /tmp/base/cmd/cloudemu/ && cp -r contrib/terraform/fixtures/gcp-lro-provider-only /tmp/base/contrib/terraform/fixtures/ && cp contrib/terraform/lifecycle_test.go /tmp/base/contrib/terraform/ && cd /tmp/base && go build -o /tmp/cloudemu-base ./cmd/cloudemu
cd /tmp/base && CLOUDEMU_BIN=/tmp/cloudemu-base go test -count=1 -v -run "TestServeStateRoundTrip//gcp/clouddns/change" ./cmd/cloudemu
cd /tmp/base && CLOUDEMU_BIN=/tmp/cloudemu-base go test -count=1 -v -run "TestServeStateRoundTrip//gcp/operation/(gke|spanner|bigtable-grpc)" ./cmd/cloudemu
cd /tmp/base/contrib/terraform && go test -count=1 -timeout 30m -v -run "TestTerraformLifecycle/gcp-lro-provider-only" .
