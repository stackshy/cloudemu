package oci_test

import (
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
)

// opsTags are the defined tags of one namespace with the key CostCenter.
func opsTags(value string) map[string]map[string]any {
	return map[string]map[string]any{"Operations": {"CostCenter": value}}
}

// TestCompartmentDefinedTagsSDK: a compartment keeps its defined tags, an
// update without any leaves them alone, and an empty map removes them.
func TestCompartmentDefinedTagsSDK(t *testing.T) {
	ctx := t.Context()
	iam := newSDKIdentity(t, newSDKHost(t))

	created, err := iam.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String("tagged"),
			Description: common.String("tagged"), DefinedTags: opsTags("42"),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, opsTags("42"), created.DefinedTags)

	for _, step := range []struct {
		update identity.UpdateCompartmentDetails
		want   map[string]map[string]any
	}{
		{identity.UpdateCompartmentDetails{Description: common.String("new")}, opsTags("42")},
		{identity.UpdateCompartmentDetails{DefinedTags: opsTags("7")}, opsTags("7")},
		{identity.UpdateCompartmentDetails{DefinedTags: map[string]map[string]any{}}, map[string]map[string]any{}},
	} {
		_, err := iam.UpdateCompartment(ctx, identity.UpdateCompartmentRequest{
			CompartmentId: created.Id, UpdateCompartmentDetails: step.update, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)

		got, err := iam.GetCompartment(ctx, identity.GetCompartmentRequest{CompartmentId: created.Id, RequestMetadata: sdkMeta})
		require.NoError(t, err)
		assert.Equal(t, step.want, got.DefinedTags)
	}
}

// TestVCNDefinedTagsSDK is the same for a VCN.
func TestVCNDefinedTagsSDK(t *testing.T) {
	ctx := t.Context()
	n := newSDKNet(t)

	created, err := n.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: n.compartment, CidrBlock: common.String("10.0.0.0/16"), DefinedTags: opsTags("42"),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, opsTags("42"), created.DefinedTags)

	for _, step := range []struct {
		update core.UpdateVcnDetails
		want   map[string]map[string]any
	}{
		{core.UpdateVcnDetails{DisplayName: common.String("new")}, opsTags("42")},
		{core.UpdateVcnDetails{DefinedTags: opsTags("7")}, opsTags("7")},
		{core.UpdateVcnDetails{DefinedTags: map[string]map[string]any{}}, map[string]map[string]any{}},
	} {
		updated, err := n.UpdateVcn(ctx, core.UpdateVcnRequest{
			VcnId: created.Id, UpdateVcnDetails: step.update, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
		assert.Equal(t, step.want, updated.DefinedTags)

		got, err := n.GetVcn(ctx, core.GetVcnRequest{VcnId: created.Id, RequestMetadata: sdkMeta})
		require.NoError(t, err)
		assert.Equal(t, step.want, got.DefinedTags)
	}
}
