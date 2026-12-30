package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{"compartment without a parent", errOf(m.CreateCompartment(ctx, driver.OCICompartmentSpec{Name: "a", Description: "d"})),
			"compartmentId is required"},
		{"compartment with a blank description", errOf(m.CreateCompartment(ctx, driver.OCICompartmentSpec{
			ParentID: tenancy, Name: "a", Description: " ",
		})), "description is required"},
		{"compartments in an unknown state", errOf(m.FindCompartments(ctx, driver.OCICompartmentFilter{
			ParentID: tenancy, LifecycleState: "GONE",
		})), "lifecycleState GONE is not one of CREATING, ACTIVE, INACTIVE, DELETING, DELETED"},
		{"dynamic group without a compartment", errOf(m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
			Name: "a", MatchingRule: fleetRule,
		})), "compartmentId is required"},
		{"dynamic group with a blank rule", errOf(m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
			CompartmentID: tenancy, Name: "a", MatchingRule: " ",
		})), "matchingRule is required"},
		{"user without a compartment", errOf(m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{Name: "a"})), "compartmentId is required"},
		{"group without a compartment", errOf(m.CreateOCIGroup(ctx, driver.OCIPrincipalSpec{Name: "a"})), "compartmentId is required"},
		{"policy without a compartment", errOf(m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{Name: "a"})), "compartmentId is required"},
		{"membership without a user", errOf(m.CreateOCIGroupMembership(ctx, "", "g")), "userId and groupId are required"},
		{"membership without a group", errOf(m.CreateOCIGroupMembership(ctx, "u", "")), "userId and groupId are required"},
		{"API key without a key", errOf(m.UploadAPIKey(ctx, "u", "")), "key is required"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}

func TestFindCompartments(t *testing.T) {
	m := newMock(t)
	dev := newCompartment(t, m, tenancy, devName)
	newCompartment(t, m, tenancy, "other")

	for _, filter := range []driver.OCICompartmentFilter{
		{ParentID: tenancy, Name: devName},
		{ParentID: tenancy, Name: devName, LifecycleState: "active"},
	} {
		got, err := m.FindCompartments(t.Context(), filter)
		if assert.NoError(t, err) && assert.Len(t, got, 1) {
			assert.Equal(t, dev, got[0].ID)
		}
	}

	none, err := m.FindCompartments(t.Context(), driver.OCICompartmentFilter{ParentID: tenancy, LifecycleState: "DELETED"})
	assert.NoError(t, err)
	assert.Empty(t, none)
}
