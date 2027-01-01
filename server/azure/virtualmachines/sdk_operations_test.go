package virtualmachines_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestSDKListOperations(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()

	client, err := armcompute.NewOperationsClient(sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatalf("NewOperationsClient: %v", err)
	}

	pager := client.NewListPager(nil)

	var ops []*armcompute.OperationValue

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("NextPage: %v", err)
		}

		ops = append(ops, page.Value...)
	}

	if len(ops) == 0 {
		t.Fatal("expected non-empty compute operations catalog")
	}

	seen := make(map[string]bool, len(ops))
	for i, op := range ops {
		if op == nil || op.Name == nil || !strings.HasPrefix(*op.Name, "Microsoft.Compute/") {
			t.Fatalf("op[%d] invalid: %+v", i, op)
		}

		if op.Display == nil || op.Display.Provider == nil || *op.Display.Provider != "Microsoft.Compute" ||
			op.Display.Resource == nil || *op.Display.Resource == "" ||
			op.Display.Operation == nil || *op.Display.Operation == "" {
			t.Errorf("op[%d] (%s) incomplete display: %+v", i, *op.Name, op.Display)
		}

		seen[*op.Name] = true
	}

	for _, want := range []string{
		"Microsoft.Compute/operations/read",
		"Microsoft.Compute/virtualMachines/read",
		"Microsoft.Compute/disks/write",
	} {
		if !seen[want] {
			t.Errorf("operations catalog missing %q", want)
		}
	}

	reqPost, err := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.URL+"/providers/Microsoft.Compute/operations?api-version=2024-03-01", nil)
	if err != nil {
		t.Fatalf("new POST request: %v", err)
	}

	respPost, err := ts.Client().Do(reqPost)
	if err != nil {
		t.Fatalf("POST operations: %v", err)
	}
	defer respPost.Body.Close()

	if respPost.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST operations status = %d, want 405", respPost.StatusCode)
	}
}
