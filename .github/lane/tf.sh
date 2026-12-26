cd contrib/terraform && go test -count=1 -timeout 30m -v -run "TestTerraformLifecycle/gcp-lro-provider-only" .
