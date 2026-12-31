package blobstorage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestStorageRefNamespaceNamesTheAccount puts one container name in the
// default account, a named account and another subscription on one engine: each
// keeps its own bytes, and deleting an account purges only its own.
func TestStorageRefNamespaceNamesTheAccount(t *testing.T) {
	ctx := t.Context()
	eng := new(enginetest.Recorder).Storage()

	subscription := func(id string) *Mock {
		return New(config.NewOptions(config.WithAccountID(id), config.WithStorageEngine(eng)))
	}

	put := func(m *Mock, account, body string) string {
		container := driver.AzureContainerKey(account, "shared")
		require.NoError(t, m.CreateBucket(ctx, container))
		require.NoError(t, m.PutObject(ctx, container, "k", []byte(body), "text/plain", nil))

		return container
	}

	a, b := subscription("sub-a"), subscription("sub-b")

	_, err := a.CreateStorageAccount(ctx, driver.StorageAccountRef{Name: "acct1", Subscription: "sub-a", ResourceGroup: "rg"})
	require.NoError(t, err)

	inDefault, inNamed := put(a, "", "default"), put(a, "acct1", "named")
	inOther := put(b, "", "other")

	require.NoError(t, a.CopyObject(ctx, inNamed, "copy", driver.CopySource{Bucket: inDefault, Key: "k"}))

	refA := config.StorageRef{Namespace: "azure/blob/sub-a/" + AccountName, Bucket: "shared", Key: "k"}
	refB := config.StorageRef{Namespace: "azure/blob/sub-b/" + AccountName, Bucket: "shared", Key: "k"}

	assert.ElementsMatch(t, []config.StorageRef{
		refA, refB,
		{Namespace: "azure/blob/sub-a/acct1", Bucket: "shared", Key: "k"},
		{Namespace: "azure/blob/sub-a/acct1", Bucket: "shared", Key: "copy"},
	}, eng.Objects())

	body := func(m *Mock, container, key string) string {
		obj, err := m.GetObject(ctx, container, key)
		require.NoError(t, err)

		return string(obj.Data)
	}

	assert.Equal(t, "named", body(a, inNamed, "k"))
	assert.Equal(t, "default", body(a, inNamed, "copy"))

	require.NoError(t, a.DeleteStorageAccount(ctx, "acct1"))
	assert.ElementsMatch(t, []config.StorageRef{refA, refB}, eng.Objects())
	assert.Equal(t, "default", body(a, inDefault, "k"))
	assert.Equal(t, "other", body(b, inOther, "k"))
}
