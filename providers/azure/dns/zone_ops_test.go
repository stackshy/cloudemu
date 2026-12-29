package dns

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestApexRecordSetsCannotBeDeleted(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	id := createTestZone(t, m)

	for _, typ := range []string{"SOA", "NS"} {
		assert.Equal(t, driver.AzureReasonApexRecordSet, cerrors.ReasonOf(m.CheckRecordSetDelete("@", typ)), typ)
		assert.Equal(t, driver.AzureReasonApexRecordSet, cerrors.ReasonOf(m.DeleteRecord(ctx, id, "@", typ)), typ)
	}

	require.NoError(t, m.CheckRecordSetDelete("sub", "NS"))
	require.NoError(t, m.CheckRecordSetDelete("@", "A"))
}

func TestFindZone(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	id := createTestZone(t, m)

	z, err := m.FindZone(ctx, scope.Scope{}, "EXAMPLE.com")
	require.NoError(t, err)
	assert.Equal(t, id, z.ID)

	_, err = m.FindZone(ctx, scope.Scope{}, "ghost.com")
	assert.True(t, cerrors.IsNotFound(err))
}
