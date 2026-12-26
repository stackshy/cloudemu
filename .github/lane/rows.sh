go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 30m -run 'TestServeStateRoundTrip//(oci|k8s)|^TestCLI$/^CL2$' ./cmd/cloudemu
CLOUDEMU_REQUIRE_TOOLS=tofu CLOUDEMU_TF_LEG=oci CLOUDEMU_BIN=/tmp/cloudemu go -C contrib/terraform test -count=1 -timeout 30m -run TestTerraformLifecycle .
