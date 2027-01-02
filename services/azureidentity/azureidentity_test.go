package azureidentity_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/azureidentity"
)

const resourceID = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Cache/redis/r1"

func TestResolve(t *testing.T) {
	const uai = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/u1"

	tests := []struct {
		name         string
		in           *azureidentity.Identity
		wantNil      bool
		wantSystem   bool
		wantAttached int
	}{
		{name: "not sent", wantNil: true},
		{name: "none", in: &azureidentity.Identity{Type: "None"}, wantNil: true},
		{name: "system assigned", in: &azureidentity.Identity{Type: "SystemAssigned"}, wantSystem: true},
		{
			name: "user assigned", wantAttached: 1,
			in: &azureidentity.Identity{Type: "UserAssigned", UserAssigned: map[string]*azureidentity.UserAssigned{uai: {}}},
		},
		{
			name: "null is not attached", wantAttached: 1,
			in: &azureidentity.Identity{Type: "UserAssigned", UserAssigned: map[string]*azureidentity.UserAssigned{uai: {}, uai + "2": nil}},
		},
		{
			name: "both", wantSystem: true, wantAttached: 1,
			in: &azureidentity.Identity{Type: "SystemAssigned, UserAssigned", UserAssigned: map[string]*azureidentity.UserAssigned{uai: {}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := azureidentity.Resolve(tt.in, resourceID)
			if tt.wantNil {
				assert.Nil(t, got)

				return
			}

			require.NotNil(t, got)
			assert.Equal(t, tt.in.Type, got.Type)
			assert.Equal(t, tt.wantSystem, got.PrincipalID != "" && got.TenantID != "")
			assert.Len(t, got.UserAssigned, tt.wantAttached)
			assert.Equal(t, got, azureidentity.Resolve(tt.in, resourceID), "the ids are stable")

			for _, u := range got.UserAssigned {
				assert.NotEmpty(t, u.PrincipalID)
				assert.NotEmpty(t, u.ClientID)
			}
		})
	}
}

func TestCloneSharesNothing(t *testing.T) {
	var none *azureidentity.Identity
	assert.Nil(t, none.Clone())

	in := &azureidentity.Identity{Type: "UserAssigned", UserAssigned: map[string]*azureidentity.UserAssigned{"a": {ClientID: "c"}}}
	out := in.Clone()
	require.Equal(t, in, out)

	out.UserAssigned["a"].ClientID = "changed"
	out.UserAssigned["b"] = &azureidentity.UserAssigned{}
	assert.Equal(t, "c", in.UserAssigned["a"].ClientID)
	assert.Len(t, in.UserAssigned, 1)
}
