package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func ptr(s string) *string { return &s }

func TestValidateVersionDate(t *testing.T) {
	tests := []struct {
		name  string
		value string
		ok    bool
	}{
		{name: "empty means none", value: "", ok: true},
		{name: "calendar date", value: "2016-08-25", ok: true},
		{name: "leap day", value: "2024-02-29", ok: true},
		{name: "rfc3339 timestamp", value: "2026-08-08T12:00:00Z", ok: false},
		{name: "not a leap year", value: "2023-02-29", ok: false},
		{name: "month out of range", value: "2026-13-01", ok: false},
		{name: "unpadded", value: "2026-8-8", ok: false},
		{name: "slashes", value: "2026/08/08", ok: false},
		{name: "surrounding space", value: " 2026-08-08", ok: false},
		{name: "free text", value: "yesterday", ok: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateVersionDate(tc.value)
			if tc.ok {
				assert.NoError(t, err)
				return
			}

			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
		})
	}
}

func TestPolicyVersionDateCreateAndUpdate(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	created, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "dated", Statements: []string{manageAllInDev},
		VersionDate: "2016-08-25",
	})
	require.NoError(t, err)
	assert.Equal(t, "2016-08-25", created.VersionDate)

	got, err := m.GetStatementPolicy(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "2016-08-25", got.VersionDate)

	// A statement change is not a version-date change.
	upd, err := m.UpdateStatementPolicy(ctx, created.ID, driver.OCIPolicyUpdate{
		Statements: []string{"Allow group Admins to read buckets in tenancy"},
	})
	require.NoError(t, err)
	assert.Equal(t, "2016-08-25", upd.VersionDate)

	// A nil VersionDate leaves it alone; a new one replaces it.
	upd, err = m.UpdateStatementPolicy(ctx, created.ID, driver.OCIPolicyUpdate{VersionDate: ptr("2020-01-31")})
	require.NoError(t, err)
	assert.Equal(t, "2020-01-31", upd.VersionDate)
	assert.Equal(t, []string{"Allow group Admins to read buckets in tenancy"}, upd.Statements)

	// An empty one clears it.
	upd, err = m.UpdateStatementPolicy(ctx, created.ID, driver.OCIPolicyUpdate{VersionDate: ptr("")})
	require.NoError(t, err)
	assert.Empty(t, upd.VersionDate)

	listed, err := m.ListStatementPolicies(ctx, tenancy)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Empty(t, listed[0].VersionDate)
}

func TestPolicyVersionDateRejected(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "bad-date", Statements: []string{manageAllInDev},
		VersionDate: "2026-08-08T12:00:00Z",
	})
	require.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	listed, err := m.ListStatementPolicies(ctx, tenancy)
	require.NoError(t, err)
	assert.Empty(t, listed, "a rejected create stores nothing")

	created, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "ok", Statements: []string{manageAllInDev},
		VersionDate: "2016-08-25",
	})
	require.NoError(t, err)

	// A bad date fails the whole update: nothing else in it is applied.
	_, err = m.UpdateStatementPolicy(ctx, created.ID, driver.OCIPolicyUpdate{
		Description: "changed",
		Statements:  []string{"Allow group Admins to read buckets in tenancy"},
		VersionDate: ptr("31-01-2020"),
	})
	require.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	got, err := m.GetStatementPolicy(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "2016-08-25", got.VersionDate)
	assert.Empty(t, got.Description)
	assert.Equal(t, []string{manageAllInDev}, got.Statements)

	versions, err := m.ListPolicyVersions(ctx, created.ID)
	require.NoError(t, err)
	assert.Len(t, versions, 1, "a rejected update records no revision")

	_, err = m.UpdateStatementPolicy(ctx, "ocid1.policy.oc1..missing", driver.OCIPolicyUpdate{VersionDate: ptr("2016-08-25")})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

// TestPolicyVersionDateUntouchedByRevisions covers the portable
// policy-version operations, which used to restamp versionDate with the
// current time.
func TestPolicyVersionDateUntouchedByRevisions(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	dated, err := m.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "dated", Statements: []string{"Allow group Admins to read buckets in tenancy"},
		VersionDate: "2016-08-25",
	})
	require.NoError(t, err)

	_, err = m.CreatePolicyVersion(ctx, driver.PolicyVersionConfig{
		PolicyARN:      dated.ID,
		PolicyDocument: "Allow group Admins to manage buckets in tenancy",
		SetAsDefault:   true,
	})
	require.NoError(t, err)
	require.NoError(t, m.SetDefaultPolicyVersion(ctx, dated.ID, "v1"))

	got, err := m.GetStatementPolicy(ctx, dated.ID)
	require.NoError(t, err)
	assert.Equal(t, "2016-08-25", got.VersionDate)

	undated, err := m.CreatePolicy(ctx, driver.PolicyConfig{
		Name: "undated", PolicyDocument: "Allow group Admins to read buckets in tenancy",
	})
	require.NoError(t, err)

	_, err = m.CreatePolicyVersion(ctx, driver.PolicyVersionConfig{
		PolicyARN: undated.ID, PolicyDocument: "Allow group Admins to manage buckets in tenancy", SetAsDefault: true,
	})
	require.NoError(t, err)

	got, err = m.GetStatementPolicy(ctx, undated.ID)
	require.NoError(t, err)
	assert.Empty(t, got.VersionDate)
}

func TestSnapshotRestoreVersionDate(t *testing.T) {
	ctx := t.Context()
	src := newMock(t)

	dated, err := src.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "dated", Statements: []string{manageAllInDev}, VersionDate: "2016-08-25",
	})
	require.NoError(t, err)

	undated, err := src.CreateStatementPolicy(ctx, &driver.OCIPolicySpec{
		CompartmentID: tenancy, Name: "undated", Statements: []string{manageAllInDev},
	})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newMock(t)
	require.NoError(t, dst.Restore(ctx, data))

	got, err := dst.GetStatementPolicy(ctx, dated.ID)
	require.NoError(t, err)
	assert.Equal(t, "2016-08-25", got.VersionDate, "a real date survives the round trip")

	got, err = dst.GetStatementPolicy(ctx, undated.ID)
	require.NoError(t, err)
	assert.Empty(t, got.VersionDate)
}
