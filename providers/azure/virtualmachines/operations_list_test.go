package virtualmachines

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestListOperations(t *testing.T) {
	m := New(config.NewOptions())

	ops, err := m.ListOperations(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, ops)

	for i, op := range ops {
		assert.True(t, strings.HasPrefix(op.Name, "Microsoft.Compute/"), "op[%d].Name = %q", i, op.Name)
		assert.Equal(t, "Microsoft.Compute", op.Provider)
		assert.NotEmpty(t, op.Resource)
		assert.NotEmpty(t, op.Operation)
		assert.NotEmpty(t, op.Description)
	}

	origName := ops[0].Name
	ops[0].Name = "mutated"

	again, err := m.ListOperations(context.Background())
	require.NoError(t, err)
	assert.Equal(t, origName, again[0].Name)
}
