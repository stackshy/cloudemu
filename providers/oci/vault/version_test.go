package vault

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// addVersion writes a new version through the OCI-shaped update path.
func addVersion(t *testing.T, m *Mock, secretID, value, name, stage string) {
	t.Helper()

	ctx := t.Context()
	_, err := m.UpdateOCISecret(ctx, secretID, &driver.OCISecretUpdate{
		Content:      []byte(value),
		ContentName:  name,
		Stage:        stage,
		ContentGiven: true,
	})
	require.NoError(t, err)
}

// stagesOf indexes a secret's version stages by version number.
func stagesOf(t *testing.T, m *Mock, secretID string) map[int64][]string {
	t.Helper()

	ctx := t.Context()
	versions, err := m.ListOCISecretVersions(ctx, secretID)
	require.NoError(t, err)

	out := make(map[int64][]string, len(versions))
	for _, v := range versions {
		out[v.VersionNumber] = v.Stages
	}

	return out
}

func TestVersionStagesSlideAsVersionsAreWritten(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "staged", "one")

	assert.Equal(t, map[int64][]string{1: {StageCurrent, StageLatest}}, stagesOf(t, m, s.ID))

	addVersion(t, m, s.ID, "two", "", StageCurrent)
	assert.Equal(t, map[int64][]string{
		1: {StagePrevious},
		2: {StageCurrent, StageLatest},
	}, stagesOf(t, m, s.ID))

	addVersion(t, m, s.ID, "three", "", StageCurrent)
	assert.Equal(t, map[int64][]string{
		1: {StageDeprecated},
		2: {StagePrevious},
		3: {StageCurrent, StageLatest},
	}, stagesOf(t, m, s.ID))

	got, err := m.GetOCISecret(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), got.CurrentVersionNumber)
}

func TestPendingVersionIsStagedButNotCurrent(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "rotating", "live")

	addVersion(t, m, s.ID, "staged", "", StagePending)
	assert.Equal(t, map[int64][]string{
		1: {StageCurrent},
		2: {StagePending, StageLatest},
	}, stagesOf(t, m, s.ID))

	// The CURRENT read still returns the live value.
	bundle, err := m.GetSecretBundle(ctx, s.ID, driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, []byte("live"), bundle.Content)

	pending, err := m.GetSecretBundle(ctx, s.ID, driver.OCIBundleSelector{Stage: StagePending})
	require.NoError(t, err)
	assert.Equal(t, []byte("staged"), pending.Content)

	// A second PENDING version deprecates the first: OCI holds only one.
	addVersion(t, m, s.ID, "restaged", "", StagePending)
	assert.Equal(t, map[int64][]string{
		1: {StageCurrent},
		2: {StageDeprecated},
		3: {StagePending, StageLatest},
	}, stagesOf(t, m, s.ID))
}

func TestPromotingAPendingVersionFinishesRotation(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "promotable", "live")

	addVersion(t, m, s.ID, "staged", "", StagePending)

	two := int64(2)

	got, err := m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{CurrentVersionNumber: &two})
	require.NoError(t, err)
	assert.Equal(t, int64(2), got.CurrentVersionNumber)

	assert.Equal(t, map[int64][]string{
		1: {StagePrevious},
		2: {StageCurrent, StageLatest},
	}, stagesOf(t, m, s.ID))

	bundle, err := m.GetSecretBundle(ctx, s.ID, driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, []byte("staged"), bundle.Content)

	// Promoting the version that is already current is a no-op.
	_, err = m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{CurrentVersionNumber: &two})
	require.NoError(t, err)

	missing := int64(99)
	_, err = m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{CurrentVersionNumber: &missing})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestNewVersionStageIsRestricted(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "restricted", "a")

	for _, stage := range []string{StagePrevious, StageDeprecated, StageLatest, "NONSENSE"} {
		_, err := m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{Content: []byte("b"), Stage: stage, ContentGiven: true})
		require.Error(t, err, stage)
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), stage)
	}
}

func TestVersionNamesAreUniquePerSecret(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "named-versions", "a")

	addVersion(t, m, s.ID, "b", "release-1", StageCurrent)

	_, err := m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{
		Content:      []byte("c"),
		ContentName:  "release-1",
		ContentGiven: true,
	})
	assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))
}

func TestBundleSelectors(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "selectable", "one")
	addVersion(t, m, s.ID, "two", "second", StageCurrent)

	two := int64(2)
	missing := int64(9)

	tests := []struct {
		name    string
		sel     driver.OCIBundleSelector
		expect  string
		errCode cerrors.Code
	}{
		{name: "default is CURRENT", expect: "two"},
		{name: "by number", sel: driver.OCIBundleSelector{VersionNumber: &two}, expect: "two"},
		{name: "by name", sel: driver.OCIBundleSelector{VersionName: "second"}, expect: "two"},
		{name: "by stage", sel: driver.OCIBundleSelector{Stage: StagePrevious}, expect: "one"},
		{name: "unknown number", sel: driver.OCIBundleSelector{VersionNumber: &missing}, errCode: cerrors.NotFound},
		{name: "unknown name", sel: driver.OCIBundleSelector{VersionName: "nope"}, errCode: cerrors.NotFound},
		{name: "empty stage", sel: driver.OCIBundleSelector{Stage: StagePending}, errCode: cerrors.NotFound},
		{name: "invalid stage", sel: driver.OCIBundleSelector{Stage: "SOON"}, errCode: cerrors.InvalidArgument},
		{
			name:    "two selectors at once",
			sel:     driver.OCIBundleSelector{VersionNumber: &two, Stage: StageCurrent},
			errCode: cerrors.InvalidArgument,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.GetSecretBundle(ctx, s.ID, tc.sel)
			if tc.errCode != cerrors.OK {
				require.Error(t, err)
				assert.Equal(t, tc.errCode, cerrors.GetCode(err))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.expect, string(got.Content))
			assert.Equal(t, s.ID, got.SecretID)
		})
	}
}

func TestGetSecretBundleByName(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "by-name", "value")

	got, err := m.GetSecretBundleByName(ctx, s.VaultID, "by-name", driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, "value", string(got.Content))

	_, err = m.GetSecretBundleByName(ctx, s.VaultID, "absent", driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.GetSecretBundle(ctx, "ocid1.vaultsecret.oc1.iad.x", driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestListSecretBundleVersionsMatchesTheManagementListing(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "listable", "a")
	addVersion(t, m, s.ID, "b", "", StageCurrent)

	bundles, err := m.ListSecretBundleVersions(ctx, s.ID)
	require.NoError(t, err)

	management, err := m.ListOCISecretVersions(ctx, s.ID)
	require.NoError(t, err)

	assert.Equal(t, management, bundles)
	require.Len(t, bundles, 2)
	assert.Equal(t, int64(1), bundles[0].VersionNumber)

	_, err = m.ListOCISecretVersions(ctx, "ocid1.vaultsecret.oc1.iad.x")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestSecretVersionScheduledDeletionAndCancellation(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "versioned", "one")
	addVersion(t, m, s.ID, "two", "", StageCurrent)
	addVersion(t, m, s.ID, "three", "", StageCurrent)
	addVersion(t, m, s.ID, "four", "", StagePending)

	// Only version 1 is DEPRECATED; the others are still in use.
	for number, stage := range map[int64]string{2: StagePrevious, 3: StageCurrent, 4: StagePending} {
		_, err := m.ScheduleSecretVersionDeletion(ctx, s.ID, number, "", "")
		assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err), stage)

		kept, err := m.GetOCISecretVersion(ctx, s.ID, number)
		require.NoError(t, err)
		assert.Contains(t, kept.Stages, stage)
		assert.Empty(t, kept.TimeOfDeletion, stage)
	}

	scheduled, err := m.ScheduleSecretVersionDeletion(ctx, s.ID, 1, "", "")
	require.NoError(t, err)
	assert.Equal(t, "2026-01-31T00:00:00Z", scheduled.TimeOfDeletion)

	_, err = m.ScheduleSecretVersionDeletion(ctx, s.ID, 1, "", "")
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	// A version pending deletion cannot be promoted back to CURRENT.
	one := int64(1)
	_, err = m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{CurrentVersionNumber: &one})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	restored, err := m.CancelSecretVersionDeletion(ctx, s.ID, 1, "")
	require.NoError(t, err)
	assert.Empty(t, restored.TimeOfDeletion)

	_, err = m.CancelSecretVersionDeletion(ctx, s.ID, 1, "")
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	_, err = m.ScheduleSecretVersionDeletion(ctx, s.ID, 99, "", "")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	got, err := m.GetOCISecretVersion(ctx, s.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(1), got.VersionNumber)

	_, err = m.GetOCISecretVersion(ctx, s.ID, 99)
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}
