cd contrib/terraform && go test -count=1 -timeout 25m -v . -run "TestTerraformLifecycle/azure-deployment" 2>&1 | tail -150
