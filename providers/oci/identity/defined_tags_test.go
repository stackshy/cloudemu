package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestCompartmentKeepsDefinedTags: the defined tags of a compartment come back
// as a copy, change with an update that names them and survive a restore.
func TestCompartmentKeepsDefinedTags(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	tags := map[string]map[string]string{"Operations": {"CostCenter": "42"}}
	want := map[string]map[string]string{"Operations": {"CostCenter": "42"}}

	created, err := m.CreateCompartment(ctx,
		driver.OCICompartmentSpec{ParentID: tenancy, Name: devName, Description: "tagged", DefinedTags: tags})
	require.NoError(t, err)

	tags["Operations"]["CostCenter"] = "changed by the caller"
	created.DefinedTags["Operations"]["CostCenter"] = "changed by the caller"

	kept, err := m.UpdateCompartment(ctx, created.ID, driver.OCIUpdate{Description: "new"})
	require.NoError(t, err)
	assert.Equal(t, want, kept.DefinedTags)

	want["Operations"]["CostCenter"] = "7"
	_, err = m.UpdateCompartment(ctx, created.ID, driver.OCIUpdate{DefinedTags: want})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored := newMock(t)
	require.NoError(t, restored.Restore(ctx, data))

	got, err := restored.GetCompartment(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, want, got.DefinedTags)
}
