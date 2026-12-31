package secretmanager

import (
	"bytes"
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Secrets of the same id in two projects stay apart across a restore, and a
// second snapshot equals the first.
func TestSnapshotKeepsProjects(t *testing.T) {
	src := newTestMock()
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")

	for value, ctx := range map[string]context.Context{"a": bg, "b": pb} {
		if _, err := src.CreateSecret(ctx, driver.SecretConfig{Name: "sec1"}, []byte(value)); err != nil {
			t.Fatalf("create %s: %v", value, err)
		}
	}

	if _, err := src.CreateSecret(bg, driver.SecretConfig{Name: "sec2"}, nil); err != nil {
		t.Fatalf("create sec2: %v", err)
	}

	first, err := snapshottest.Take(bg, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(bg, first); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	for value, ctx := range map[string]context.Context{"a": bg, "b": pb} {
		if v, err := dst.GetSecretValue(ctx, "sec1", ""); err != nil || string(v.Value) != value {
			t.Errorf("restored sec1 = %+v, %v; want %q", v, err, value)
		}
	}

	if _, err := dst.GetSecret(pb, "sec2"); err == nil {
		t.Error("sec2 of the default project is visible in p-b after the restore")
	}

	second, err := snapshottest.Take(bg, dst, snapshot.Options{})
	if err != nil {
		t.Fatalf("second Snapshot: %v", err)
	}

	if !bytes.Equal(first.State, second.State) {
		t.Fatalf("round trip changed the snapshot:\n%s\n%s", first.State, second.State)
	}
}

func TestPatchRestoredVersionAliases(t *testing.T) {
	m, _ := newClockMock()
	ctx := t.Context()

	// Older snapshots can contain aliases that are no longer valid on write.
	state := []byte(`{"secrets":{"p/s":{"info":{"Name":"s","VersionAliases":{"new":"1","LATEST":"2","prod":"01"}}}}}`)
	require.NoError(t, m.Restore(ctx, snapshot.Segment{State: state}))

	got, err := m.PatchSecret(ctx, "s", driver.GCPSecretPatch{SetLabels: true, Labels: map[string]string{"env": "prod"}})
	require.NoError(t, err)
	assert.Equal(t, "prod", got.Tags["env"])
	assert.Equal(t, map[string]string{"new": "1", "LATEST": "2", "prod": "01"}, got.VersionAliases)

	_, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{SetVersionAliases: true, VersionAliases: got.VersionAliases})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	repaired, err := m.PatchSecret(ctx, "s", driver.GCPSecretPatch{SetVersionAliases: true, VersionAliases: map[string]string{"prod": "1"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"prod": "1"}, repaired.VersionAliases)
}

func TestSecretIAMCondition(t *testing.T) {
	m, _ := newClockMock()
	ctx := t.Context()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)

	initial, err := m.GetSecretIAMPolicy(ctx, "s")
	require.NoError(t, err)
	condition := resourceiamdriver.Expr{Title: "temporary", Expression: "request.time < timestamp('2030-01-01T00:00:00Z')"}
	policy := driver.GCPIAMPolicy{Etag: initial.Etag, Bindings: []driver.GCPIAMBinding{{
		Role: "roles/viewer", Members: []string{"user:alice@example.com"}, Condition: &condition,
	}}}

	for _, version := range []int{0, 1} {
		policy.Version = version
		_, err = m.SetSecretIAMPolicy(ctx, "s", policy)
		assert.True(t, cerrors.IsInvalidArgument(err), "version %d: %v", version, err)
	}

	policy.Version = 3
	set, err := m.SetSecretIAMPolicy(ctx, "s", policy)
	require.NoError(t, err)
	require.Len(t, set.Bindings, 1)
	require.Equal(t, &condition, set.Bindings[0].Condition)

	// Neither the input nor the returned policy should alias the stored condition.
	want := condition
	condition.Expression = "false"
	set.Bindings[0].Condition.Title = "changed"
	_, err = m.SetSecretIAMPolicy(ctx, "s", driver.GCPIAMPolicy{Version: 1, Etag: set.Etag})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)
	dst, _ := newClockMock()
	require.NoError(t, dst.Restore(ctx, seg))
	legacy, err := dst.GetSecretIAMPolicy(ctx, "s")
	require.NoError(t, err)
	require.Len(t, legacy.Bindings, 1)
	assert.Equal(t, 1, legacy.Version)
	assert.Nil(t, legacy.Bindings[0].Condition)
	assert.Regexp(t, "^roles/viewer_withcond_[0-9a-f]+$", legacy.Bindings[0].Role)
	for _, version := range []int{0, 1} {
		view, err := dst.GetSecretIAMPolicyVersion(ctx, "s", version)
		require.NoError(t, err)
		assert.Equal(t, legacy, view)
	}
	_, err = dst.GetSecretIAMPolicyVersion(ctx, "s", 2)
	assert.True(t, cerrors.IsInvalidArgument(err))
	got, err := dst.GetSecretIAMPolicyVersion(ctx, "s", 3)
	require.NoError(t, err)
	assert.Equal(t, set.Etag, got.Etag)
	require.Len(t, got.Bindings, 1)
	assert.Equal(t, &want, got.Bindings[0].Condition)
}
