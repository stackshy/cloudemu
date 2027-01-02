package servicebus_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
)

// TestSDKNamespaceLocationIsImmutable: a PUT or a PATCH with another location is
// 409 InvalidResourceLocation and leaves the namespace where it is.
func TestSDKNamespaceLocationIsImmutable(t *testing.T) {
	ts := pubsubServer(t)
	c := newClientFactory(t, ts).NewNamespacesClient()
	ctx := context.Background()

	if _, err := createNSWith(ctx, c, "ns-loc", armservicebus.SBNamespace{}); err != nil {
		t.Fatalf("create: %v", err)
	}

	_, putErr := c.BeginCreateOrUpdate(ctx, rgName, "ns-loc", armservicebus.SBNamespace{Location: to.Ptr("westus")}, nil)
	_, patchErr := c.Update(ctx, rgName, "ns-loc", armservicebus.SBNamespaceUpdateParameters{Location: to.Ptr("westus")}, nil)

	for verb, err := range map[string]error{"PUT": putErr, "PATCH": patchErr} {
		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusConflict || re.ErrorCode != "InvalidResourceLocation" {
			t.Errorf("%s with another location = %v, want 409 InvalidResourceLocation", verb, err)
		}
	}

	got, err := c.Get(ctx, rgName, "ns-loc", nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if *got.Location != "eastus" {
		t.Errorf("location = %s, want eastus", *got.Location)
	}
}
