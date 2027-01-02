package blobstorage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestStorageOperations(t *testing.T) {
	m := New(config.NewOptions())
	ops, err := m.ListOperations(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, ops)

	seen := make(map[string]bool, len(ops))
	for _, op := range ops {
		assert.False(t, seen[op.Name], "duplicate operation %s", op.Name)
		seen[op.Name] = true
		assert.Equal(t, "Microsoft.Storage", op.Provider)
		assert.NotEmpty(t, op.Resource)
		assert.NotEmpty(t, op.Description)
	}

	ops[0].Name = "changed"
	next, err := m.ListOperations(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, next)
	assert.NotEqual(t, "changed", next[0].Name)
}
