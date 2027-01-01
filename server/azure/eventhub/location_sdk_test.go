package eventhub_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestSDKNamespaceLocationIsImmutable: a PUT or a PATCH with another location is
// 409 InvalidResourceLocation and leaves the namespace where it is.
func TestSDKNamespaceLocationIsImmutable(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	c, err := armeventhub.NewNamespacesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewNamespacesClient: %v", err)
	}

	createNamespace(t, ctx, c)

	moved := armeventhub.EHNamespace{Location: to.Ptr("westus")}
	_, putErr := c.BeginCreateOrUpdate(ctx, rgName, nsName, moved, nil)
	_, patchErr := c.Update(ctx, rgName, nsName, moved, nil)

	for verb, err := range map[string]error{"PUT": putErr, "PATCH": patchErr} {
		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusConflict || re.ErrorCode != "InvalidResourceLocation" {
			t.Errorf("%s with another location = %v, want 409 InvalidResourceLocation", verb, err)
		}
	}

	got, err := c.Get(ctx, rgName, nsName, nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if *got.Location != "eastus" {
		t.Errorf("location = %s, want eastus", *got.Location)
	}
}
