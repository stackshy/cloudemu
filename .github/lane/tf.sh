cd contrib/terraform && go test -count=1 -v -timeout 40m -run 'TestTerraformLifecycle/(azure-disk|azure-core)' .
