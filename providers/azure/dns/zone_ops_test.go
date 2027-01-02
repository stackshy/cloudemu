package dns

import (
	"context"
	"sync"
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

// Of several creates at once exactly one gets the zone, and a zone of the same
// name in another resource group does not count.
func TestCreateZoneIfAbsent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	cfg := driver.ZoneConfig{Name: "example.com", Scope: scope.Scope{Subscription: "sub", ResourceGroup: "rg"}}

	errs := make([]error, 10)

	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, errs[i] = m.CreateZoneIfAbsent(ctx, cfg)
		}()
	}

	wg.Wait()

	created := 0

	for _, err := range errs {
		if err == nil {
			created++
			continue
		}

		assert.Equal(t, cerrors.Aborted, cerrors.GetCode(err))
	}

	assert.Equal(t, 1, created)

	cfg.Scope.ResourceGroup = "other"
	_, err := m.CreateZoneIfAbsent(ctx, cfg)
	require.NoError(t, err)
}

func TestZoneNamesIgnoreLetterCase(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	in := scope.Scope{Subscription: "sub", ResourceGroup: "rg"}

	created, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "Example.com", Scope: in})
	require.NoError(t, err)

	_, err = m.CreateZoneIfAbsent(ctx, driver.ZoneConfig{Name: "example.COM", Scope: in})
	assert.Equal(t, cerrors.Aborted, cerrors.GetCode(err))

	updated, err := m.UpdateZone(ctx, driver.ZoneConfig{Name: "example.com", Scope: in, Tags: map[string]string{"env": "dev"}})
	require.NoError(t, err)
	assert.Equal(t, created.ID, updated.ID)
	assert.Equal(t, "Example.com", updated.Name)

	zones, err := m.ListZones(ctx, in)
	require.NoError(t, err)
	assert.Len(t, zones, 1)
}

func TestUpdateZoneTagsClearAndKeep(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	in := scope.Scope{Subscription: "sub", ResourceGroup: "rg"}

	created, err := m.CreateZone(ctx, driver.ZoneConfig{
		Name:  "example.com",
		Scope: in,
		Tags:  map[string]string{"k": "v"},
	})
	require.NoError(t, err)

	// Nil tags leaves existing tags unchanged.
	kept, err := m.UpdateZone(ctx, driver.ZoneConfig{Name: "example.com", Scope: in})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"k": "v"}, kept.Tags)

	// Empty non-nil map clears all tags.
	cleared, err := m.UpdateZone(ctx, driver.ZoneConfig{Name: "example.com", Scope: in, Tags: map[string]string{}})
	require.NoError(t, err)
	assert.Empty(t, cleared.Tags)

	got, err := m.GetZone(ctx, created.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Tags)
}
