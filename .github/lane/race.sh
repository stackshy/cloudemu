go test -race -count=1 ./providers/gcp/spanner ./providers/gcp/clouddns ./server/grpc/bigtableadmin ./providers/operations ./providers/gcp/gke
cd contrib/terraform && go test -count=1 -timeout 30m -v -run "TestTerraformLifecycle/gcp-lro-provider-only" .
