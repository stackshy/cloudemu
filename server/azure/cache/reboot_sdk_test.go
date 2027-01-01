package cache_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"
)

func TestSDKRedisForceReboot(t *testing.T) {
	ctx := context.Background()
	client := newRedisClient(t)
	all := armredis.RebootParameters{RebootType: to.Ptr(armredis.RebootTypeAllNodes)}

	_, err := client.ForceReboot(ctx, "rg-1", "ghost", all, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
		t.Fatalf("reboot of a missing cache: got %v, want 404", err)
	}

	poller, err := client.BeginCreate(ctx, "rg-1", "rb1", armredis.CreateParameters{
		Location: to.Ptr("eastus"),
		Properties: &armredis.CreateProperties{
			SKU: &armredis.SKU{
				Name: to.Ptr(armredis.SKUNameStandard), Family: to.Ptr(armredis.SKUFamilyC), Capacity: to.Ptr[int32](1),
			},
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	if err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := client.ForceReboot(ctx, "rg-1", "rb1", all, nil)
	if err != nil || got.Message == nil || *got.Message == "" {
		t.Fatalf("reboot: %v, %v", got.Message, err)
	}

	_, err = client.ForceReboot(ctx, "rg-1", "rb1", armredis.RebootParameters{}, nil)
	if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest {
		t.Fatalf("reboot without a type: got %v, want 400", err)
	}
}
