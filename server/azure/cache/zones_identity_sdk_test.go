package cache_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSDKAzureCacheZonesAndIdentity verifies zones and identity, which sit next
// to properties in the body, read back after create and after a PATCH that sends
// neither, and that identity type None detaches the identity.
func TestSDKAzureCacheZonesAndIdentity(t *testing.T) {
	const name = "zoned-cache"

	client := newRedisClient(t)
	ctx := context.Background()

	poller, err := client.BeginCreate(ctx, testRG, name, armredis.CreateParameters{
		Location: to.Ptr("eastus"), Zones: []*string{to.Ptr("1"), to.Ptr("2")},
		Identity: &armredis.ManagedServiceIdentity{Type: to.Ptr(armredis.ManagedServiceIdentityTypeSystemAssigned)},
		Properties: &armredis.CreateProperties{SKU: &armredis.SKU{
			Name: to.Ptr(armredis.SKUNamePremium), Family: to.Ptr(armredis.SKUFamilyP), Capacity: to.Ptr[int32](1),
		}},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	update := func(params armredis.UpdateParameters) {
		t.Helper()

		p, err := client.BeginUpdate(ctx, testRG, name, params, nil)
		require.NoError(t, err)
		_, err = p.PollUntilDone(ctx, nil)
		require.NoError(t, err)
	}

	update(armredis.UpdateParameters{Tags: map[string]*string{"k": to.Ptr("v")}})

	got, err := client.Get(ctx, testRG, name, nil)
	require.NoError(t, err)
	assert.Equal(t, []*string{to.Ptr("1"), to.Ptr("2")}, got.Zones)
	require.NotNil(t, got.Identity)
	assert.Equal(t, armredis.ManagedServiceIdentityTypeSystemAssigned, *got.Identity.Type)
	require.NotNil(t, got.Identity.PrincipalID)
	require.NotNil(t, got.Identity.TenantID)

	update(armredis.UpdateParameters{
		Identity: &armredis.ManagedServiceIdentity{Type: to.Ptr(armredis.ManagedServiceIdentityTypeNone)},
	})

	got, err = client.Get(ctx, testRG, name, nil)
	require.NoError(t, err)
	assert.Nil(t, got.Identity)
	assert.Len(t, got.Zones, 2)
}
