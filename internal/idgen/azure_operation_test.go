package idgen

import "testing"

func TestAzureOperationPath(t *testing.T) {
	const want = "/subscriptions/s/providers/Microsoft.Compute/locations/eastus/operationStatuses/op-1"
	if got := AzureOperationPath("s", "eastus", "Microsoft.Compute", "op-1"); got != want {
		t.Errorf("AzureOperationPath = %q, want %q", got, want)
	}

	const result = "/subscriptions/s/providers/Microsoft.KeyVault/locations/westus/operationResults/op-1"
	if got := AzureLocationPath("s", "westus", "Microsoft.KeyVault", "operationResults", "op-1"); got != result {
		t.Errorf("AzureLocationPath = %q, want %q", got, result)
	}
}
