package ai

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrivateEndpointConnectionKeepsDescription(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	_, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus", Kind: "OpenAI",
	})
	require.NoError(t, err)

	c, err := m.PutPrivateEndpointConnectionWithDescription(ctx, "rg-1", "acct-1", "pec-1", "Approved", "hello")
	require.NoError(t, err)
	assert.Equal(t, "hello", c.Description)

	got, err := m.GetPrivateEndpointConnection(ctx, "rg-1", "acct-1", "pec-1")
	require.NoError(t, err)
	assert.Equal(t, "hello", got.Description)
}
