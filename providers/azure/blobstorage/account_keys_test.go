package blobstorage

import (
	"context"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListStorageAccountKeys(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	keys, err := m.ListStorageAccountKeys(ctx, "acct1")
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Equal(t, "key1", keys[0].KeyName)
	assert.Equal(t, "key2", keys[1].KeyName)
	assert.NotEmpty(t, keys[0].Value)
	assert.Equal(t, "Full", keys[0].Permissions)

	// Keys are stable across calls.
	again, err := m.ListStorageAccountKeys(ctx, "acct1")
	require.NoError(t, err)
	assert.Equal(t, keys[0].Value, again[0].Value)
}

func TestRegenerateStorageAccountKey(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	before, err := m.ListStorageAccountKeys(ctx, "acct1")
	require.NoError(t, err)

	after, err := m.RegenerateStorageAccountKey(ctx, "acct1", "key1")
	require.NoError(t, err)
	require.Len(t, after, 2)
	assert.NotEqual(t, before[0].Value, after[0].Value, "key1 rotates")
	assert.Equal(t, before[1].Value, after[1].Value, "key2 unchanged")
}

func TestRegenerateStorageAccountKeyInvalidName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.RegenerateStorageAccountKey(ctx, "acct1", "key9")
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

// TestKeysUnderLock: of many first reads one key pair is kept, and rotations of
// both keys at the same time lose none.
func TestKeysUnderLock(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const callers = 32

	first := make([]string, callers)

	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			keys, err := m.ListStorageAccountKeys(ctx, "acct1")
			if err == nil && len(keys) == 2 {
				first[i] = keys[0].Value + keys[1].Value
			}
		})
	}
	wg.Wait()

	for i := range first {
		require.Equal(t, first[0], first[i], "two first reads got different keys")
	}

	for range callers {
		before, err := m.ListStorageAccountKeys(ctx, "acct1")
		require.NoError(t, err)

		for _, name := range []string{"key1", "key2"} {
			wg.Go(func() { _, _ = m.RegenerateStorageAccountKey(ctx, "acct1", name) })
		}
		wg.Wait()

		after, err := m.ListStorageAccountKeys(ctx, "acct1")
		require.NoError(t, err)
		require.NotEqual(t, before[0].Value, after[0].Value, "the rotation of key1 was lost")
		require.NotEqual(t, before[1].Value, after[1].Value, "the rotation of key2 was lost")
	}
}
