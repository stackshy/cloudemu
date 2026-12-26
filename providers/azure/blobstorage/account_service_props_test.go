package blobstorage

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Blob service properties set on an ARM account (blobServices/default) apply
// to that account's containers, not only to the default account.
func TestAccountBlobServicePropsApplyToItsContainers(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	mustCreateAccount(t, m, "acct1", "s1", "rg1")

	ctr := driver.AzureContainerKey("acct1", "data")
	require.NoError(t, m.CreateBucket(ctx, ctr))
	require.NoError(t, m.SetBlobServiceProperties(ctx, "acct1",
		driver.BlobServiceProperties{IsVersioningEnabled: true}))

	require.NoError(t, m.PutObject(ctx, ctr, "v.txt", []byte("v1"), "text/plain", nil))
	require.NoError(t, m.PutObject(ctx, ctr, "v.txt", []byte("v2"), "text/plain", nil))

	versions, err := m.ListBlobVersions(ctx, ctr, driver.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, versions.Versions, 2, "versioning on acct1 must version acct1 blobs")

	// The default account is unaffected.
	require.NoError(t, m.CreateBucket(ctx, "plain"))
	require.NoError(t, m.PutObject(ctx, "plain", "v.txt", []byte("v1"), "text/plain", nil))

	head, err := m.HeadObject(ctx, "plain", "v.txt")
	require.NoError(t, err)
	assert.Empty(t, head.VersionID)

	// Soft delete on another account.
	mustCreateAccount(t, m, "acct2", "s1", "rg1")
	ctr2 := driver.AzureContainerKey("acct2", "data")
	require.NoError(t, m.CreateBucket(ctx, ctr2))
	require.NoError(t, m.SetBlobServiceProperties(ctx, "acct2",
		driver.BlobServiceProperties{DeleteRetentionEnabled: true, DeleteRetentionDays: 7}))
	require.NoError(t, m.PutObject(ctx, ctr2, "d.txt", []byte("x"), "text/plain", nil))
	require.NoError(t, m.DeleteObject(ctx, ctr2, "d.txt"))
	require.NoError(t, m.UndeleteBlob(ctx, ctr2, "d.txt"))

	_, err = m.HeadObject(ctx, ctr2, "d.txt")
	require.NoError(t, err, "undelete restores a soft-deleted blob of acct2")
}

func TestAppendBlockConditions(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))
	_, err := m.CreateAppendBlob(ctx, "ctr", "log", "text/plain", nil)
	require.NoError(t, err)

	_, _, _, err = m.AppendBlock(ctx, "ctr", "log", []byte("abc"))
	require.NoError(t, err)

	pos, small := int64(0), int64(4)

	_, _, _, err = m.AppendBlockWithConditions(ctx, "ctr", "log", []byte("d"), driver.AppendBlockConditions{AppendPosition: &pos})
	requireOpError(t, err, cerrors.FailedPrecondition, "AppendPositionConditionNotMet")

	_, _, _, err = m.AppendBlockWithConditions(ctx, "ctr", "log", []byte("de"), driver.AppendBlockConditions{MaxSize: &small})
	requireOpError(t, err, cerrors.FailedPrecondition, "MaxBlobSizeConditionNotMet")

	at := int64(3)

	offset, blocks, _, err := m.AppendBlockWithConditions(ctx, "ctr", "log", []byte("d"),
		driver.AppendBlockConditions{AppendPosition: &at, MaxSize: &small})
	require.NoError(t, err)
	assert.Equal(t, int64(3), offset)
	assert.Equal(t, 2, blocks)
}

func TestEncryptionScopes(t *testing.T) {
	ctx := context.Background()
	m, clk := newMock()

	_, _, err := m.PutEncryptionScope(ctx, "nope", &driver.EncryptionScope{Name: "scope1"})
	require.Error(t, err, "account must exist")

	mustCreateAccount(t, m, "acct1", "s1", "rg1")

	out, created, err := m.PutEncryptionScope(ctx, "acct1", &driver.EncryptionScope{Name: "scope1"})
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "Microsoft.Storage", out.Source)
	assert.Equal(t, "Enabled", out.State)

	_, _, err = m.PutEncryptionScope(ctx, "acct1", &driver.EncryptionScope{Name: "kvscope", Source: "Microsoft.KeyVault"})
	require.Error(t, err, "a Key Vault scope needs a key URI")

	clk.Advance(time.Second)

	out.State = "Disabled"
	upd, created, err := m.PutEncryptionScope(ctx, "acct1", &out)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, out.CreationTime, upd.CreationTime)
	assert.NotEqual(t, upd.CreationTime, upd.LastModifiedTime)

	list, err := m.ListEncryptionScopes(ctx, "acct1")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Disabled", list[0].State)

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored, _ := newMock()
	require.NoError(t, restored.Restore(ctx, snap))

	got, err := restored.GetEncryptionScope(ctx, "acct1", "scope1")
	require.NoError(t, err)
	assert.Equal(t, upd, got)

	require.NoError(t, m.DeleteStorageAccount(ctx, "acct1"))

	list, _ = m.ListEncryptionScopes(ctx, "acct1")
	assert.Empty(t, list, "deleting the account drops its scopes")
}

func TestEncryptionScopeNameAndConcurrentCreate(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	mustCreateAccount(t, m, "acct1", "s1", "rg1")

	for _, name := range []string{"ab", "Upper", "bad_name", "-lead", "trail-", "dou--ble"} {
		_, _, err := m.PutEncryptionScope(ctx, "acct1", &driver.EncryptionScope{Name: name})
		require.Error(t, err, "name %q", name)
	}

	const racers = 8

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for range racers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, c, err := m.PutEncryptionScope(ctx, "acct1", &driver.EncryptionScope{Name: "scope-1"})
			if err == nil && c {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, 1, created, "exactly one concurrent PUT reports a create")
}
