git worktree add /tmp/t a2552c3b6
cp -R contrib/terraform/fixtures/gcp-lro-services /tmp/t/contrib/terraform/fixtures/
cp contrib/terraform/lifecycle_test.go /tmp/t/contrib/terraform/
cd /tmp/t
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go -C contrib/terraform test -count=1 -v -run "TestTerraformLifecycle/gcp-lro-services" .
