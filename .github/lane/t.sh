go test -count=1 ./server/gcp -run TestFailedPreconditionSites -v
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run "TestServeWireErrors/gcp/error/(disk-in-use|bigquery-stale-etag)" -v
cd contrib/terraform && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 . -run "TestTerraformLifecycle/^gcp-conflicts$" -v
