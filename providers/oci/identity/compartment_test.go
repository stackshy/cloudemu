package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestCompartmentCRUD(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	created, err := m.CreateCompartment(ctx, driver.OCICompartmentSpec{
		ParentID:    tenancy,
		Name:        devName,
		Description: "engineering",
	})
	require.NoError(t, err)
	assert.Equal(t, tenancy, created.ParentID)
	assert.Equal(t, lifecycleActive, created.LifecycleState)

	got, err := m.GetCompartment(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, devName, got.Name)

	updated, err := m.UpdateCompartment(ctx, created.ID, driver.OCIUpdate{
		Name:        "development",
		Description: "renamed",
	})
	require.NoError(t, err)
	assert.Equal(t, "development", updated.Name)
	assert.Equal(t, "renamed", updated.Description)

	deleted, err := m.DeleteCompartment(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, string(scope.StateDeleted), deleted.LifecycleState)
	assert.Regexp(t, `^development\.\w{8}$`, deleted.Name)

	got, err = m.GetCompartment(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, deleted, got, "a deleted compartment stays readable")

	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(errOf(m.DeleteCompartment(ctx, created.ID))))
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(errOf(m.UpdateCompartment(ctx, created.ID, driver.OCIUpdate{Name: "x"}))))
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(errOf(m.CreateCompartment(ctx, driver.OCICompartmentSpec{ParentID: created.ID,
		Name: "x", Description: "d"}))))

	newCompartment(t, m, tenancy, "development") // the name is free again
}

func TestTenancyIsTheRootCompartment(t *testing.T) {
	m := newMock(t)

	root, err := m.GetCompartment(t.Context(), tenancy)
	require.NoError(t, err)
	assert.Equal(t, rootName, root.Name)
	assert.Empty(t, root.ParentID, "the root compartment has no parent")
}

func TestCompartmentErrors(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	dev := newCompartment(t, m, tenancy, devName)

	_, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: dev, Name: "alice"})
	require.NoError(t, err)

	tests := []struct {
		name string
		call func() error
		code cerrors.Code
	}{
		{
			name: "missing name",
			call: func() error {
				_, err := m.CreateCompartment(ctx, driver.OCICompartmentSpec{ParentID: tenancy, Description: "d"})
				return err
			},
			code: cerrors.InvalidArgument,
		},
		{
			name: "duplicate sibling name",
			call: func() error {
				_, err := m.CreateCompartment(ctx, driver.OCICompartmentSpec{ParentID: tenancy, Name: devName, Description: "d"})
				return err
			},
			code: cerrors.AlreadyExists,
		},
		{
			name: "unknown parent",
			call: func() error {
				_, err := m.CreateCompartment(ctx, driver.OCICompartmentSpec{
					ParentID: "ocid1.compartment.oc1..missing", Name: "x", Description: "d",
				})
				return err
			},
			code: cerrors.NotFound,
		},
		{
			name: "delete unknown",
			call: func() error { return errOf(m.DeleteCompartment(ctx, "ocid1.compartment.oc1..missing")) },
			code: cerrors.NotFound,
		},
		{
			name: "list unknown parent",
			call: func() error {
				_, err := m.ListCompartments(ctx, "ocid1.compartment.oc1..missing", false)
				return err
			},
			code: cerrors.NotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.code, cerrors.GetCode(tc.call()))
		})
	}
}

// TestIdentityNamesFollowOCIConstraints pins the naming rule real OCI applies
// to compartments, users and groups.
func TestIdentityNamesFollowOCIConstraints(t *testing.T) {
	ctx := t.Context()
	tooLong := strings.Repeat("a", maxNameLength+1)

	tests := []struct {
		name string
		call func(m *Mock, name string) error
	}{
		{
			name: "compartment",
			call: func(m *Mock, name string) error {
				_, err := m.CreateCompartment(ctx, driver.OCICompartmentSpec{ParentID: tenancy, Name: name, Description: "d"})
				return err
			},
		},
		{
			name: "compartment rename",
			call: func(m *Mock, name string) error {
				id := newCompartment(t, m, tenancy, "keep")
				_, err := m.UpdateCompartment(ctx, id, driver.OCIUpdate{Name: name})

				return err
			},
		},
		{
			name: "user",
			call: func(m *Mock, name string) error {
				_, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: name})
				return err
			},
		},
		{
			name: "group",
			call: func(m *Mock, name string) error {
				_, err := m.CreateOCIGroup(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: name})
				return err
			},
		},
		{
			name: "dynamic group",
			call: func(m *Mock, name string) error {
				_, err := m.CreateRole(ctx, driver.RoleConfig{Name: name})
				return err
			},
		},
		{
			name: "OCI dynamic group",
			call: func(m *Mock, name string) error {
				_, err := m.CreateOCIDynamicGroup(ctx, driver.OCIDynamicGroupSpec{
					CompartmentID: tenancy, Name: name, MatchingRule: fleetRule,
				})
				return err
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, bad := range []string{"has a space", tooLong, "slash/name"} {
				assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tc.call(newMock(t), bad)), bad)
			}

			require.NoError(t, tc.call(newMock(t), "dev.team_1-a"))
		})
	}
}

// TestUserNamesAllowPlusAndAt covers issue #2336: OCI lets a user name carry
// '+' and '@' so an email address can be a user name, while a group name keeps
// the stricter set. A space or a slash is refused for both.
func TestUserNamesAllowPlusAndAt(t *testing.T) {
	ctx := t.Context()

	for _, name := range []string{"jane@example.com", "jane+test"} {
		m := newMock(t)

		user, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: name})
		require.NoError(t, err, name)
		assert.Equal(t, name, user.Name)

		_, err = m.CreateOCIGroup(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: name})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), name)
	}

	for _, bad := range []string{"has a space", "slash/name", "jane+test@example.com bad"} {
		m := newMock(t)
		_, err := m.CreateOCIUser(ctx, driver.OCIPrincipalSpec{CompartmentID: tenancy, Name: bad})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), bad)
	}
}

func TestDeleteCompartmentSeesADynamicGroup(t *testing.T) {
	m := newMock(t)
	dev := newCompartment(t, m, tenancy, devName)

	// CreateRole always lands in the configured compartment, so place one in
	// dev directly; the emptiness check must still see it.
	m.dynamicGroups.Set("dg", &dynamicGroup{
		ID: "dg", Name: "fleet", Scope: scope.Scope{Compartment: dev},
	})

	got, err := m.DeleteCompartment(t.Context(), dev)
	require.NoError(t, err)
	assert.Contains(t, got.DeleteFailure, "dg")
	assert.Equal(t, lifecycleActive, got.LifecycleState)
}

func TestSameNameAllowedInDifferentParents(t *testing.T) {
	m := newMock(t)
	dev := newCompartment(t, m, tenancy, devName)

	// "shared" under the tenancy and under dev are different compartments.
	a := newCompartment(t, m, tenancy, "shared")
	b := newCompartment(t, m, dev, "shared")

	assert.NotEqual(t, a, b)
}

func TestListCompartmentsNestsOnlyInSubtree(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	dev := newCompartment(t, m, tenancy, devName)
	staging := newCompartment(t, m, tenancy, "staging")
	team := newCompartment(t, m, dev, "team")
	svc := newCompartment(t, m, team, "svc")

	tests := []struct {
		name    string
		parent  string
		subtree bool
		want    []string
	}{
		{name: "direct children of tenancy", parent: tenancy, want: []string{dev, staging}},
		{name: "tenancy subtree", parent: tenancy, subtree: true, want: []string{dev, staging, team, svc}},
		{name: "direct children of dev", parent: dev, want: []string{team}},
		{name: "dev subtree", parent: dev, subtree: true, want: []string{team, svc}},
		{name: "leaf has no children", parent: svc, want: nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.ListCompartments(ctx, tc.parent, tc.subtree)
			require.NoError(t, err)

			ids := make([]string, 0, len(got))
			for _, c := range got {
				ids = append(ids, c.ID)
			}

			assert.ElementsMatch(t, tc.want, ids)
		})
	}
}

func TestCoversWalksAncestry(t *testing.T) {
	m := newMock(t)
	dev := newCompartment(t, m, tenancy, devName)
	team := newCompartment(t, m, dev, "team")
	staging := newCompartment(t, m, tenancy, "staging")

	tests := []struct {
		name     string
		ancestor string
		target   string
		want     bool
	}{
		{name: "self", ancestor: dev, target: dev, want: true},
		{name: "child", ancestor: dev, target: team, want: true},
		{name: "tenancy covers everything", ancestor: tenancy, target: team, want: true},
		{name: "sibling", ancestor: dev, target: staging},
		{name: "upwards", ancestor: team, target: dev},
		{name: "unknown target", ancestor: tenancy, target: "ocid1.compartment.oc1..missing"},
		{name: "empty", ancestor: "", target: dev},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, m.covers(tc.ancestor, tc.target))
		})
	}
}

func TestResolvePathWalksNames(t *testing.T) {
	m := newMock(t)
	dev := newCompartment(t, m, tenancy, devName)
	team := newCompartment(t, m, dev, "team")

	got, ok := m.resolvePath(tenancy, "dev:team")
	require.True(t, ok)
	assert.Equal(t, team, got)

	_, ok = m.resolvePath(tenancy, "dev:missing")
	assert.False(t, ok)
}

// errOf keeps the error of a call whose value a test does not read.
func errOf[T any](_ T, err error) error { return err }

// TestNonEmptyCompartmentFails: the delete of a compartment that holds anything
// is accepted, its work request fails, and the compartment is ACTIVE again.
func TestNonEmptyCompartmentFails(t *testing.T) {
	opts := config.NewOptions(config.WithTenancyOCID(tenancy))
	ops := operations.New(opts.Clock, operations.Limits{})
	api := NewAPI(New(opts), intercept.New(opts, "oci", intercept.WithOperations(ops)), "identity")
	ctx := t.Context()

	dev := newCompartment(t, api.Mock, tenancy, devName)

	child, err := api.CreateCompartment(ctx, driver.OCICompartmentSpec{ParentID: dev, Name: "child", Description: "d"})
	require.NoError(t, err)

	workRequest := func() opdriver.Operation {
		all, err := ops.ListOperations(ctx, tenancy, opdriver.Filter{Type: "DELETE_COMPARTMENT", Target: dev})
		require.NoError(t, err)
		require.NotEmpty(t, all)

		return all[len(all)-1]
	}

	got, err := api.DeleteCompartment(ctx, dev)
	require.NoError(t, err)
	assert.Equal(t, lifecycleActive, got.LifecycleState)
	assert.Equal(t, devName, got.Name)

	failed := workRequest()
	require.NotNil(t, failed.Err)
	assert.Contains(t, failed.Err.Message, child.ID)

	require.NoError(t, errOf(api.DeleteCompartment(ctx, child.ID)))

	got, err = api.DeleteCompartment(ctx, dev)
	require.NoError(t, err)
	assert.Equal(t, string(scope.StateDeleted), got.LifecycleState, "a deleted child does not keep its parent")
}
