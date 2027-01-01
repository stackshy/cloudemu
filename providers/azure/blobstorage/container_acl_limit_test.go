package blobstorage

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestContainerAccessPolicyLimit(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	policies := make([]driver.SignedIdentifier, 5)
	for i := range policies {
		policies[i] = driver.SignedIdentifier{ID: fmt.Sprintf("policy-%d", i), Permission: "r"}
	}

	require.NoError(t, m.SetContainerAccessPolicy(ctx, "ctr", "", policies))
	access, stored, err := m.ContainerAccessPolicy(ctx, "ctr")
	require.NoError(t, err)
	assert.Equal(t, "", access)
	require.Len(t, stored, 5)
	assert.Equal(t, policies, stored)

	six := append(append([]driver.SignedIdentifier(nil), policies...), driver.SignedIdentifier{ID: "policy-5", Permission: "r"})
	err = m.SetContainerAccessPolicy(ctx, "ctr", "container", six)
	require.Error(t, err)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	access, stored, err = m.ContainerAccessPolicy(ctx, "ctr")
	require.NoError(t, err)
	assert.Equal(t, "", access)
	assert.Equal(t, policies, stored)
}
