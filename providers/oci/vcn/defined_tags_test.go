package vcn_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestVCNKeepsDefinedTags: the defined tags of a VCN come back as a copy, can be
// replaced and survive a restore.
func TestVCNKeepsDefinedTags(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	tags := map[string]map[string]string{"Operations": {"CostCenter": "42"}}

	created, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: vcnCIDR, DefinedTags: tags})
	require.NoError(t, err)

	tags["Operations"]["CostCenter"] = "changed by the caller"
	created.DefinedTags["Operations"]["CostCenter"] = "changed by the caller"

	got, err := m.DescribeVPCs(ctx, []string{created.ID})
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]string{"Operations": {"CostCenter": "42"}}, got[0].DefinedTags)

	want := map[string]map[string]string{"Operations": {"CostCenter": "7"}}
	require.NoError(t, m.SetVCNDefinedTags(created.ID, want))
	assert.True(t, cerrors.IsNotFound(m.SetVCNDefinedTags("ocid1.vcn.oc1..none", want)))

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored := newMock(t)
	require.NoError(t, restored.Restore(ctx, data))

	got, err = restored.DescribeVPCs(ctx, []string{created.ID})
	require.NoError(t, err)
	assert.Equal(t, want, got[0].DefinedTags)
}
