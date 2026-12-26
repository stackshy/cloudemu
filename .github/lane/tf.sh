git checkout a2552c3b6 -- providers server services
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go -C contrib/terraform test -count=1 -v -run "TestTerraformLifecycle/gcp-lro-services" .
