cd contrib/terraform && go test -count=1 -timeout 25m -v . -run "TestTerraformLifecycle/azure-deployment"
