package signalr_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/signalr/armsignalr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKRegenerateKey rotates the keys with the real SDK: the answer has the
// new key, ListKeys reads the same, and an unknown key type is refused.
func TestSDKRegenerateKey(t *testing.T) {
	ctx := context.Background()

	// The whole server: the SDK polls the operation at the URL it is given.
	srv := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAccountID("sub1"))))
	t.Cleanup(srv.Close)

	code, raw := do(t, srv, http.MethodPut, "/subscriptions/sub1/resourceGroups/rg1?api-version=2021-04-01", `{"location":"eastus"}`)
	require.Equal(t, http.StatusCreated, code, "%s", raw)

	client := newSDKClient(t, srv)

	create, err := client.BeginCreateOrUpdate(ctx, "rg1", "sig1", armsignalr.ResourceInfo{
		Location: to.Ptr("eastus"),
		SKU:      &armsignalr.ResourceSKU{Name: to.Ptr("Standard_S1"), Capacity: to.Ptr[int32](1)},
	}, nil)
	require.NoError(t, err)

	_, err = create.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	regenerate := func(keyType armsignalr.KeyType) (armsignalr.Keys, error) {
		poller, err := client.BeginRegenerateKey(ctx, "rg1", "sig1", armsignalr.RegenerateKeyParameters{KeyType: &keyType}, nil)
		if err != nil {
			return armsignalr.Keys{}, err
		}

		resp, err := poller.PollUntilDone(ctx, nil)

		return resp.Keys, err
	}

	before, err := client.ListKeys(ctx, "rg1", "sig1", nil)
	require.NoError(t, err)

	rotated, err := regenerate(armsignalr.KeyTypePrimary)
	require.NoError(t, err)
	assert.NotEqual(t, *before.PrimaryKey, *rotated.PrimaryKey)
	assert.Contains(t, *rotated.PrimaryConnectionString, *rotated.PrimaryKey)
	assert.Equal(t, *before.SecondaryKey, *rotated.SecondaryKey)

	after, err := client.ListKeys(ctx, "rg1", "sig1", nil)
	require.NoError(t, err)
	assert.Equal(t, rotated, after.Keys)

	_, err = regenerate("Bogus")

	var respErr *azcore.ResponseError

	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, http.StatusBadRequest, respErr.StatusCode)
	assert.Equal(t, "InvalidParameter", respErr.ErrorCode)
	assert.Contains(t, respErr.Error(), "Bogus")
}

// TestWireRegenerateKeyErrors checks that a missing resource is a 404 whatever
// the body holds, and that a longer path is no action.
func TestWireRegenerateKeyErrors(t *testing.T) {
	srv := newServer(t)
	path := basePath + "sig1/regenerateKey" + apiVer

	for _, body := range []string{"", `{"keyType":"Bogus"}`, `{"keyType":"Primary"}`} {
		code, raw := do(t, srv, http.MethodPost, path, body)
		if code != http.StatusNotFound || errorCode(t, raw) != "ResourceNotFound" {
			t.Errorf("missing resource, body %q: %d %s, want 404 ResourceNotFound", body, code, raw)
		}
	}

	if code, raw := do(t, srv, http.MethodPut, basePath+"sig1"+apiVer, createBody); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, raw)
	}

	if code, raw := do(t, srv, http.MethodPost, path, ""); code != http.StatusBadRequest || errorCode(t, raw) != "InvalidRequestContent" {
		t.Errorf("no body: %d %s, want 400 InvalidRequestContent", code, raw)
	}

	before := keys(t, srv)

	code, raw := do(t, srv, http.MethodPost, basePath+"sig1/regenerateKey/more"+apiVer, `{"keyType":"Primary"}`)
	if code != http.StatusNotFound || keys(t, srv) != before {
		t.Errorf("longer path: %d %s, want 404 and the same keys", code, raw)
	}
}

func keys(t *testing.T, srv *httptest.Server) string {
	t.Helper()

	code, raw := do(t, srv, http.MethodPost, basePath+"sig1/listKeys"+apiVer, "")
	if code != http.StatusOK {
		t.Fatalf("listKeys: %d %s", code, raw)
	}

	return string(raw)
}
