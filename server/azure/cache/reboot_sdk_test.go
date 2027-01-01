package cache_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestSDKRedisForceReboot(t *testing.T) {
	ctx := context.Background()
	client := newRedisClient(t)
	all := armredis.RebootParameters{RebootType: to.Ptr(armredis.RebootTypeAllNodes)}

	_, err := client.ForceReboot(ctx, "rg-1", "ghost", all, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound || re.ErrorCode != "ResourceNotFound" {
		t.Fatalf("reboot of a missing cache: got %v, want 404 ResourceNotFound", err)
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
	if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest || re.ErrorCode != "InvalidParameter" {
		t.Fatalf("reboot without a type: got %v, want 400 InvalidParameter", err)
	}
}

// A path longer than forceReboot is not a reboot.
func TestWireForceRebootPathDepth(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Cache: cloudP.Cache}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, testSub, testRG)

	url := ts.URL + "/subscriptions/" + testSub + "/resourceGroups/" + testRG +
		"/providers/Microsoft.Cache/redis/ghost/forceReboot/extra?api-version=2024-03-01"

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(`{"rebootType":"AllNodes"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}

	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	// The reboot itself would answer that the cache is not found.
	if res.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "InvalidResourceType") {
		t.Errorf("got %d %s", res.StatusCode, body)
	}
}
