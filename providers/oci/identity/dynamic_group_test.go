package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	fleetName = "fleet"
	fleetRule = "ALL {instance.compartment.id = 'ocid1.compartment.oc1..dev'}"
)

// strPtr returns a pointer to s, for the optional fields of an update.
func strPtr(s string) *string { return &s }

func newDynamicGroup(t *testing.T, m *Mock) *driver.OCIDynamicGroupInfo {
	t.Helper()

	dg, err := m.CreateOCIDynamicGroup(t.Context(), driver.OCIDynamicGroupSpec{
		CompartmentID: tenancy,
		Name:          fleetName,
		Description:   "every instance in dev",
		MatchingRule:  fleetRule,
		FreeformTags:  map[string]string{"team": "infra"},
	})
	require.NoError(t, err)

	return dg
}

func TestDynamicGroupLifecycle(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	dg := newDynamicGroup(t, m)
	assert.True(t, strings.HasPrefix(dg.ID, "ocid1.dynamicgroup.oc1.."), "got %q", dg.ID)
	assert.Equal(t, tenancy, dg.CompartmentID)
	assert.Equal(t, fleetRule, dg.MatchingRule)
	assert.Equal(t, lifecycleActive, dg.LifecycleState)
	assert.Equal(t, "2026-08-08T12:00:00Z", dg.TimeCreated)

	got, err := m.GetOCIDynamicGroup(ctx, dg.ID)
	require.NoError(t, err)
	assert.Equal(t, dg, got)

	list, err := m.ListOCIDynamicGroups(ctx, tenancy)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, dg.ID, list[0].ID)

	other, err := m.ListOCIDynamicGroups(ctx, "ocid1.compartment.oc1..other")
	require.NoError(t, err)
	assert.Empty(t, other)

	newRule := "ANY {resource.type = 'fnfunc'}"
	upd, err := m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{MatchingRule: strPtr(newRule)})
	require.NoError(t, err)
	assert.Equal(t, newRule, upd.MatchingRule)
	assert.Equal(t, "every instance in dev", upd.Description, "an absent field leaves the value alone")
	assert.Equal(t, map[string]string{"team": "infra"}, upd.FreeformTags)

	upd, err = m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{
		Description: strPtr("functions"), FreeformTags: map[string]string{},
	})
	require.NoError(t, err)
	assert.Equal(t, "functions", upd.Description)
	assert.Empty(t, upd.FreeformTags)

	require.NoError(t, m.DeleteOCIDynamicGroup(ctx, dg.ID))

	_, err = m.GetOCIDynamicGroup(ctx, dg.ID)
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(m.DeleteOCIDynamicGroup(ctx, dg.ID)))

	_, err = m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{Description: strPtr("x")})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestCreateDynamicGroupRejects(t *testing.T) {
	m := newMock(t)
	newDynamicGroup(t, m)

	tests := []struct {
		name string
		spec driver.OCIDynamicGroupSpec
		want cerrors.Code
	}{
		{name: "no name", spec: driver.OCIDynamicGroupSpec{CompartmentID: tenancy, MatchingRule: fleetRule}, want: cerrors.InvalidArgument},
		{name: "bad name", spec: driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: "a b", MatchingRule: fleetRule},
			want: cerrors.InvalidArgument},
		{name: "no matching rule", spec: driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: "other"}, want: cerrors.InvalidArgument},
		{name: "duplicate name", spec: driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: fleetName, MatchingRule: fleetRule},
			want: cerrors.AlreadyExists},
		{name: "duplicate ignoring case", spec: driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: "FLEET",
			MatchingRule: fleetRule}, want: cerrors.AlreadyExists},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.CreateOCIDynamicGroup(t.Context(), tc.spec)
			assert.Equal(t, tc.want, cerrors.GetCode(err))
		})
	}
}

func TestCreateDynamicGroupDefaultsCompartment(t *testing.T) {
	m := newMock(t)

	dg, err := m.CreateOCIDynamicGroup(t.Context(), driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: fleetName,
		MatchingRule: fleetRule})
	require.NoError(t, err)
	assert.Equal(t, m.opts.CompartmentID, dg.CompartmentID)
}

// OCI dynamic groups and the portable driver's roles are one store, so either
// surface sees what the other created.
func TestDynamicGroupsArePortableRoles(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	dg := newDynamicGroup(t, m)

	role, err := m.GetRole(ctx, fleetName)
	require.NoError(t, err)
	assert.Equal(t, dg.ID, role.ID)
	assert.Equal(t, fleetRule, role.AssumeRolePolicyDoc)

	_, err = m.CreateRole(ctx, driver.RoleConfig{Name: fleetName})
	assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))

	other, err := m.CreateRole(ctx, driver.RoleConfig{Name: "batch", AssumeRolePolicyDoc: fleetRule})
	require.NoError(t, err)

	got, err := m.GetOCIDynamicGroup(ctx, other.ID)
	require.NoError(t, err)
	assert.Equal(t, "batch", got.Name)
}

func TestDynamicGroupNameLengthBoundary(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
		CompartmentID: tenancy, Name: strings.Repeat("a", maxNameLength), MatchingRule: fleetRule,
	})
	require.NoError(t, err, "a name of exactly the limit is accepted")

	_, err = m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
		CompartmentID: tenancy, Name: strings.Repeat("b", maxNameLength+1), MatchingRule: fleetRule,
	})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}

func TestEmptyDynamicGroupUpdateChangesNothing(t *testing.T) {
	m := newMock(t)
	dg := newDynamicGroup(t, m)

	got, err := m.UpdateOCIDynamicGroup(t.Context(), dg.ID, driver.OCIDynamicGroupUpdate{})
	require.NoError(t, err)
	assert.Equal(t, dg, got)
}

// The mock hands out copies, so a caller mutating a returned or supplied tag
// map cannot reach into the stored record.
func TestDynamicGroupTagsAreCopied(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	tags := map[string]string{"team": "infra"}
	dg, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
		CompartmentID: tenancy, Name: fleetName, MatchingRule: fleetRule, FreeformTags: tags,
	})
	require.NoError(t, err)

	tags["team"] = "changed"
	dg.FreeformTags["team"] = "changed too"

	got, err := m.GetOCIDynamicGroup(ctx, dg.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "infra"}, got.FreeformTags)
}

func TestDynamicGroupWithoutTagsHasAnEmptyMap(t *testing.T) {
	m := newMock(t)

	dg, err := m.CreateOCIDynamicGroup(t.Context(), driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: fleetName,
		MatchingRule: fleetRule})
	require.NoError(t, err)
	assert.NotNil(t, dg.FreeformTags)
	assert.Empty(t, dg.FreeformTags)
}

func TestDeletedDynamicGroupNameIsReusable(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	first := newDynamicGroup(t, m)
	require.NoError(t, m.DeleteOCIDynamicGroup(ctx, first.ID))

	second := newDynamicGroup(t, m)
	assert.NotEqual(t, first.ID, second.ID, "a recreated dynamic group gets a new OCID")
}

func TestListDynamicGroupsReturnsEveryGroupInTheCompartment(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	dev := newCompartment(t, m, tenancy, devName)

	for _, name := range []string{"charlie", "alpha", "bravo"} {
		_, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
			CompartmentID: tenancy, Name: name, MatchingRule: fleetRule,
		})
		require.NoError(t, err)
	}

	_, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{CompartmentID: dev, Name: "indev", MatchingRule: fleetRule})
	require.NoError(t, err)

	list, err := m.ListOCIDynamicGroups(ctx, tenancy)
	require.NoError(t, err)

	names := make([]string, 0, len(list))
	for _, dg := range list {
		names = append(names, dg.Name)
	}

	assert.ElementsMatch(t, []string{"alpha", "bravo", "charlie"}, names)

	inDev, err := m.ListOCIDynamicGroups(ctx, dev)
	require.NoError(t, err)
	require.Len(t, inDev, 1)
	assert.Equal(t, "indev", inDev[0].Name)
}

func TestDeleteCompartmentRefusedWhileAnOCIDynamicGroupIsInIt(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	dev := newCompartment(t, m, tenancy, devName)

	dg, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{CompartmentID: dev, Name: fleetName, MatchingRule: fleetRule})
	require.NoError(t, err)

	kept, err := m.DeleteCompartment(ctx, dev)
	require.NoError(t, err)
	assert.Contains(t, kept.DeleteFailure, dg.ID)
	assert.Equal(t, lifecycleActive, kept.LifecycleState)

	require.NoError(t, m.DeleteOCIDynamicGroup(ctx, dg.ID))

	gone, err := m.DeleteCompartment(ctx, dev)
	require.NoError(t, err)
	assert.Empty(t, gone.DeleteFailure)
}

// Every field the OCI surface sets survives a snapshot and restore under the
// same OCID.
func TestDynamicGroupSurvivesSnapshotRestore(t *testing.T) {
	ctx := t.Context()
	src := newMock(t)
	dg := newDynamicGroup(t, src)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newMock(t)
	require.NoError(t, dst.Restore(ctx, data))

	got, err := dst.GetOCIDynamicGroup(ctx, dg.ID)
	require.NoError(t, err)
	assert.Equal(t, dg, got)
}

// Deleting through the portable driver removes the OCI resource, and the
// other way round.
func TestDynamicGroupDeletesCrossSurfaces(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	dg := newDynamicGroup(t, m)
	require.NoError(t, m.DeleteRole(ctx, fleetName))

	_, err := m.GetOCIDynamicGroup(ctx, dg.ID)
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	dg = newDynamicGroup(t, m)
	require.NoError(t, m.DeleteOCIDynamicGroup(ctx, dg.ID))

	_, err = m.GetRole(ctx, fleetName)
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

// OCI makes a group name unique across user groups and dynamic groups, in
// either order of creation, ignoring case, on both the OCI and portable
// surfaces.
func TestGroupAndDynamicGroupNamesAreOneNamespace(t *testing.T) {
	ctx := t.Context()

	t.Run("dynamic group after group", func(t *testing.T) {
		m := newMock(t)
		_, err := m.CreateOCIGroup(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: "Ops"})
		require.NoError(t, err)

		_, err = m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: "ops", MatchingRule: fleetRule})
		assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))

		_, err = m.CreateRole(ctx, driver.RoleConfig{Name: "OPS"})
		assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))
	})

	t.Run("group after dynamic group", func(t *testing.T) {
		m := newMock(t)
		newDynamicGroup(t, m)

		_, err := m.CreateOCIGroup(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: "Fleet"})
		assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))

		_, err = m.CreateGroup(ctx, driver.GroupConfig{Name: "FLEET"})
		assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))
	})

	t.Run("a user may share a dynamic group's name", func(t *testing.T) {
		m := newMock(t)
		newDynamicGroup(t, m)

		_, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: fleetName})
		require.NoError(t, err)
	})

	t.Run("the name is free again once the holder is deleted", func(t *testing.T) {
		m := newMock(t)
		g, err := m.CreateOCIGroup(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: fleetName})
		require.NoError(t, err)
		require.NoError(t, m.DeleteOCIGroup(ctx, g.ID))

		newDynamicGroup(t, m)
	})
}

func TestWhitespaceMatchingRuleIsRejected(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	dg := newDynamicGroup(t, m)

	for _, rule := range []string{" ", "\t\n", "   "} {
		_, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{CompartmentID: tenancy, Name: "other", MatchingRule: rule})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "create %q", rule)

		_, err = m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{
			MatchingRule: strPtr(rule), Description: strPtr("changed"),
		})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "update %q", rule)
	}

	got, err := m.GetOCIDynamicGroup(ctx, dg.ID)
	require.NoError(t, err)
	assert.Equal(t, dg, got, "a refused update changes nothing")
}

// An update can clear the description, as terraform-provider-oci does when
// the attribute is set to "", but can never empty the matching rule.
func TestDynamicGroupUpdateCanClearTheDescription(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	dg := newDynamicGroup(t, m)

	upd, err := m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{Description: strPtr("")})
	require.NoError(t, err)
	assert.Empty(t, upd.Description)
	assert.Equal(t, fleetRule, upd.MatchingRule, "an absent rule is left alone")

	got, err := m.GetOCIDynamicGroup(ctx, dg.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Description)

	_, err = m.UpdateOCIDynamicGroup(ctx, dg.ID, driver.OCIDynamicGroupUpdate{MatchingRule: strPtr("")})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}
