package vault

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func requireState(t *testing.T, m *Mock, keyID, want string) {
	t.Helper()

	k, err := m.GetKey(keyID)
	require.NoError(t, err)
	require.Equal(t, want, k.LifecycleState)
}

func TestDisableAndEnableKey(t *testing.T) {
	m := newTestMock()
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	_, err := m.EnableKey(keyID, "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "an ENABLED key cannot be enabled")

	k, err := m.DisableKey(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateDisabled, k.LifecycleState)

	_, err = m.DisableKey(keyID, "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "a DISABLED key cannot be disabled")

	// A disabled key cannot be rotated, updated or encrypt a new secret.
	_, err = m.CreateKeyVersion(keyID)
	assert.True(t, cerrors.IsFailedPrecondition(err))

	_, err = m.UpdateKey(keyID, Update{FreeformTags: map[string]string{"a": "b"}})
	assert.True(t, cerrors.IsFailedPrecondition(err))

	_, err = m.CreateOCISecret(&SecretSpec{VaultID: vaultID, KeyID: keyID, Name: "s"})
	assert.True(t, cerrors.IsFailedPrecondition(err))

	k, err = m.EnableKey(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, k.LifecycleState)

	_, err = m.CreateKeyVersion(keyID)
	require.NoError(t, err)

	_, err = m.EnableKey("ocid1.key.oc1.iad.x", "")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

// Terraform's oracle/oci provider sends UpdateKey with the key's own name and
// tags before EnableKey, so that update must pass on a DISABLED key.
func TestUpdateThatChangesNothingPassesOnADisabledKey(t *testing.T) {
	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	name, tags := "tf-key", map[string]string{"env": "dev"}
	_, err := m.UpdateKey(keyID, Update{DisplayName: &name, FreeformTags: tags})
	require.NoError(t, err)

	disabled, err := m.DisableKey(keyID, "")
	require.NoError(t, err)

	for _, upd := range []Update{{}, {DisplayName: &name, FreeformTags: tags}} {
		k, err := m.UpdateKey(keyID, upd)
		require.NoError(t, err)
		assert.Equal(t, disabled, k, "nothing changes, the etag included")
	}

	renamed := "other"
	for _, upd := range []Update{
		{DisplayName: &renamed},
		{DisplayName: &name, FreeformTags: map[string]string{}},
	} {
		_, err = m.UpdateKey(keyID, upd)
		assert.True(t, cerrors.IsFailedPrecondition(err), "a real change still needs an ENABLED key")
	}

	_, err = m.UpdateKey(keyID, Update{IfMatch: "stale"})
	require.Error(t, err, "if-match is still checked")

	k, err := m.EnableKey(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, k.LifecycleState)

	_, err = m.ScheduleKeyDeletion(keyID, "", "")
	require.NoError(t, err)

	_, err = m.UpdateKey(keyID, Update{})
	assert.True(t, cerrors.IsFailedPrecondition(err), "a key pending deletion takes no update")
}

// New secret content is encrypted under the key, so a DISABLED one refuses it.
func TestDisabledKeyRefusesNewSecretContent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	s, err := m.CreateOCISecret(&SecretSpec{VaultID: vaultID, KeyID: keyID, Name: "s", Content: []byte("one")})
	require.NoError(t, err)

	_, err = m.DisableKey(keyID, "")
	require.NoError(t, err)

	content := &SecretUpdate{ContentGiven: true, Content: []byte("two")}

	_, err = m.UpdateOCISecret(s.ID, content)
	assert.True(t, cerrors.IsFailedPrecondition(err))

	_, err = m.PutSecretValue(ctx, "s", []byte("two"))
	assert.True(t, cerrors.IsFailedPrecondition(err))

	versions, err := m.ListSecretVersions(ctx, "s")
	require.NoError(t, err)
	assert.Len(t, versions, 1, "a refused update adds no version")

	description := "metadata needs no key"
	_, err = m.UpdateOCISecret(s.ID, &SecretUpdate{Description: &description})
	require.NoError(t, err)

	_, err = m.EnableKey(keyID, "")
	require.NoError(t, err)

	_, err = m.UpdateOCISecret(s.ID, content)
	require.NoError(t, err)
}

func TestKeyPendingDeletionCannotBeSwitched(t *testing.T) {
	m := newTestMock()
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	_, err := m.ScheduleVaultDeletion(vaultID, "", "")
	require.NoError(t, err)

	_, err = m.DisableKey(keyID, "")
	assert.True(t, cerrors.IsFailedPrecondition(err))

	_, err = m.EnableKey(keyID, "")
	assert.True(t, cerrors.IsFailedPrecondition(err))

	// The key's own cancellation does not bring its vault back.
	_, err = m.CancelKeyDeletion(keyID, "")
	require.NoError(t, err)

	_, err = m.DisableKey(keyID, "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "the vault is still pending deletion")
}

// Canceling a deletion restores the state the key was in before it, whether
// the key or its vault was scheduled.
func TestCancelDeletionKeepsAKeyDisabled(t *testing.T) {
	m := newTestMock()
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	_, err := m.DisableKey(keyID, "")
	require.NoError(t, err)

	_, err = m.ScheduleKeyDeletion(keyID, "", "")
	require.NoError(t, err)

	k, err := m.CancelKeyDeletion(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateDisabled, k.LifecycleState)
	assert.Empty(t, k.TimeOfDeletion)

	_, err = m.ScheduleVaultDeletion(vaultID, "", "")
	require.NoError(t, err)
	requireState(t, m, keyID, StatePendingDeletion)

	_, err = m.CancelVaultDeletion(vaultID, "")
	require.NoError(t, err)
	requireState(t, m, keyID, StateDisabled)
}

func TestKeySwitchSettlesUnderAsyncSettle(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	k, err := m.DisableKey(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateDisabling, k.LifecycleState)

	for name, call := range map[string]func() error{
		"enable":   func() error { _, err := m.EnableKey(keyID, ""); return err },
		"schedule": func() error { _, err := m.ScheduleKeyDeletion(keyID, "", ""); return err },
		"rotate":   func() error { _, err := m.CreateKeyVersion(keyID); return err },
	} {
		assert.True(t, cerrors.IsFailedPrecondition(call()), "%s while DISABLING", name)
	}

	clock.Advance(settle.DefaultKeyStateSettle)
	requireState(t, m, keyID, StateDisabled)

	k, err = m.EnableKey(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateEnabling, k.LifecycleState)

	// A vault deletion cuts the switch short, and cancels back to its result.
	_, err = m.ScheduleVaultDeletion(vaultID, "", "")
	require.NoError(t, err)
	requireState(t, m, keyID, StatePendingDeletion)

	_, err = m.CancelVaultDeletion(vaultID, "")
	require.NoError(t, err)
	requireState(t, m, keyID, StateEnabled)
}

func TestPortableCreateReplacesADisabledDefaultKey(t *testing.T) {
	m := newTestMock()

	_, err := m.CreateSecret(t.Context(), driver.SecretConfig{Name: "a"}, []byte("v"))
	require.NoError(t, err)

	_, err = m.DisableKey(m.defaultKeyID, "")
	require.NoError(t, err)

	disabled := m.defaultKeyID

	_, err = m.CreateSecret(t.Context(), driver.SecretConfig{Name: "b"}, []byte("v"))
	require.NoError(t, err)
	assert.NotEqual(t, disabled, m.defaultKeyID)
}

func TestKeyVersionScheduledDeletion(t *testing.T) {
	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	k, err := m.GetKey(keyID)
	require.NoError(t, err)

	first := k.CurrentKeyVersion

	_, err = m.ScheduleKeyVersionDeletion(keyID, first, "", "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "the current version cannot be deleted")

	_, err = m.CreateKeyVersion(keyID)
	require.NoError(t, err)

	// The window is 7 to 30 days, inclusive; the clock reads 2026-01-01.
	for at, ok := range map[string]bool{
		"2026-01-07T23:59:59Z": false,
		"2026-01-08T00:00:00Z": true,
		"2026-01-31T00:00:00Z": true,
		"2026-01-31T00:00:01Z": false,
		"tomorrow":             false,
	} {
		kv, err := m.ScheduleKeyVersionDeletion(keyID, first, at, "")
		if !ok {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), at)
			continue
		}

		require.NoError(t, err, at)
		assert.Equal(t, at, kv.TimeOfDeletion)

		_, err = m.CancelKeyVersionDeletion(keyID, first, "")
		require.NoError(t, err)
	}

	kv, err := m.ScheduleKeyVersionDeletion(keyID, first, "", "")
	require.NoError(t, err)
	assert.Equal(t, StatePendingDeletion, kv.LifecycleState)
	assert.Equal(t, "2026-01-31T00:00:00Z", kv.TimeOfDeletion, "30 days by default")

	_, err = m.ScheduleKeyVersionDeletion(keyID, first, "", "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "already scheduled")

	kv, err = m.CancelKeyVersionDeletion(keyID, first, "")
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, kv.LifecycleState)
	assert.Empty(t, kv.TimeOfDeletion)

	_, err = m.CancelKeyVersionDeletion(keyID, first, "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "not scheduled")

	_, err = m.ScheduleKeyVersionDeletion(keyID, "ocid1.keyversion.oc1.iad.x", "", "")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.ScheduleKeyDeletion(keyID, "", "")
	require.NoError(t, err)

	_, err = m.ScheduleKeyVersionDeletion(keyID, first, "", "")
	assert.True(t, cerrors.IsFailedPrecondition(err), "the key is pending deletion")
}

// etagCase is one mutation: how to run it, and how to read the etag it guards.
type etagCase struct {
	name   string
	mutate func(ifMatch string) error
	etag   func() string
}

func etagCases(t *testing.T, m *Mock) []etagCase {
	t.Helper()

	s := newSecret(t, m, testCompartment, "s", "v")
	vaultID, keyID := s.VaultID, s.KeyID
	addVersion(t, m, s.ID, "v2", "", StageCurrent)

	k, err := m.GetKey(keyID)
	require.NoError(t, err)

	oldVersion := k.CurrentKeyVersion

	_, err = m.CreateKeyVersion(keyID)
	require.NoError(t, err)

	vaultEtag := func() string { v, _ := m.GetVault(vaultID); return v.Etag }
	keyEtag := func() string { k, _ := m.GetKey(keyID); return k.Etag }
	kvEtag := func() string { kv, _ := m.GetKeyVersion(keyID, oldVersion); return kv.Etag }
	secretEtag := func() string { s, _ := m.GetOCISecret(s.ID); return s.Etag }
	svEtag := func() string { v, _ := m.GetOCISecretVersion(s.ID, 1); return v.Etag }

	return []etagCase{
		{"update vault", func(e string) error { _, err := m.UpdateVault(vaultID, Update{IfMatch: e}); return err }, vaultEtag},
		{"move vault", func(e string) error {
			_, err := m.ChangeVaultCompartment(vaultID, otherCompart, e)
			return err
		}, vaultEtag},
		{"update key", func(e string) error { _, err := m.UpdateKey(keyID, Update{IfMatch: e}); return err }, keyEtag},
		{"move key", func(e string) error { _, err := m.ChangeKeyCompartment(keyID, otherCompart, e); return err }, keyEtag},
		{"disable key", func(e string) error { _, err := m.DisableKey(keyID, e); return err }, keyEtag},
		{"enable key", func(e string) error { _, err := m.EnableKey(keyID, e); return err }, keyEtag},
		{"schedule key version", func(e string) error {
			_, err := m.ScheduleKeyVersionDeletion(keyID, oldVersion, "", e)
			return err
		}, kvEtag},
		{"cancel key version", func(e string) error {
			_, err := m.CancelKeyVersionDeletion(keyID, oldVersion, e)
			return err
		}, kvEtag},
		{"schedule key", func(e string) error { _, err := m.ScheduleKeyDeletion(keyID, "", e); return err }, keyEtag},
		{"cancel key", func(e string) error { _, err := m.CancelKeyDeletion(keyID, e); return err }, keyEtag},
		{"schedule vault", func(e string) error { _, err := m.ScheduleVaultDeletion(vaultID, "", e); return err }, vaultEtag},
		{"cancel vault", func(e string) error { _, err := m.CancelVaultDeletion(vaultID, e); return err }, vaultEtag},
		{"update secret", func(e string) error {
			_, err := m.UpdateOCISecret(s.ID, &SecretUpdate{IfMatch: e})
			return err
		}, secretEtag},
		{"move secret", func(e string) error {
			_, err := m.ChangeSecretCompartment(s.ID, otherCompart, e)
			return err
		}, secretEtag},
		{"schedule secret version", func(e string) error {
			_, err := m.ScheduleSecretVersionDeletion(s.ID, 1, "", e)
			return err
		}, svEtag},
		{"cancel secret version", func(e string) error {
			_, err := m.CancelSecretVersionDeletion(s.ID, 1, e)
			return err
		}, svEtag},
		{"schedule secret", func(e string) error { _, err := m.ScheduleOCISecretDeletion(s.ID, "", e); return err }, secretEtag},
		{"cancel secret", func(e string) error { _, err := m.CancelOCISecretDeletion(s.ID, e); return err }, secretEtag},
	}
}

func TestIfMatchGuardsEveryMutation(t *testing.T) {
	m := newTestMock()

	for _, tc := range etagCases(t, m) {
		before := tc.etag()
		require.NotEmpty(t, before, tc.name)

		err := tc.mutate("stale")
		require.ErrorIs(t, err, ErrNoEtagMatch, tc.name)
		assert.True(t, cerrors.IsFailedPrecondition(err), tc.name)
		require.Equal(t, before, tc.etag(), "%s: a refused mutation changes nothing", tc.name)

		require.NoError(t, tc.mutate(before), tc.name)
		require.NotEqual(t, before, tc.etag(), "%s: a mutation changes the etag", tc.name)
	}
}

// Mutations that change a resource other than the one they name change that
// resource's etag too.
func TestEtagFollowsIndirectChanges(t *testing.T) {
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "s", "v1")

	k, err := m.GetKey(s.KeyID)
	require.NoError(t, err)

	_, err = m.CreateKeyVersion(s.KeyID)
	require.NoError(t, err)

	rotated, err := m.GetKey(s.KeyID)
	require.NoError(t, err)
	assert.NotEqual(t, k.Etag, rotated.Etag, "a rotation changes currentKeyVersion")

	v1, err := m.GetOCISecretVersion(s.ID, 1)
	require.NoError(t, err)

	_, err = m.PutSecretValue(t.Context(), "s", []byte("v2"))
	require.NoError(t, err)

	demoted, err := m.GetOCISecretVersion(s.ID, 1)
	require.NoError(t, err)
	assert.NotEqual(t, v1.Etag, demoted.Etag, "a new version demotes the old one")

	updated, err := m.GetOCISecret(s.ID)
	require.NoError(t, err)
	assert.NotEqual(t, s.Etag, updated.Etag)

	_, err = m.ScheduleVaultDeletion(s.VaultID, "", "")
	require.NoError(t, err)

	pending, err := m.GetKey(s.KeyID)
	require.NoError(t, err)
	assert.NotEqual(t, rotated.Etag, pending.Etag, "a vault deletion moves its keys")
}

func TestSnapshotPreservesKeyStateAndEtags(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	src := New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	_, keyID := newVaultAndKey(t, src, testCompartment)

	k, err := src.GetKey(keyID)
	require.NoError(t, err)

	first := k.CurrentKeyVersion

	_, err = src.CreateKeyVersion(keyID)
	require.NoError(t, err)

	pending, err := src.ScheduleKeyVersionDeletion(keyID, first, "", "")
	require.NoError(t, err)

	disabling, err := src.DisableKey(keyID, "")
	require.NoError(t, err)
	require.Equal(t, StateDisabling, disabling.LifecycleState)

	data, err := src.Snapshot(t.Context(), false)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(t.Context(), data))

	got, err := dst.GetKey(keyID)
	require.NoError(t, err)
	assert.Equal(t, StateDisabled, got.LifecycleState, "a settling switch restores settled")
	assert.Equal(t, disabling.Etag, got.Etag)

	kv, err := dst.GetKeyVersion(keyID, first)
	require.NoError(t, err)
	assert.Equal(t, *pending, *kv)

	// A deletion scheduled on a disabled key still cancels to DISABLED.
	_, err = dst.ScheduleKeyDeletion(keyID, "", got.Etag)
	require.NoError(t, err)

	data, err = dst.Snapshot(t.Context(), false)
	require.NoError(t, err)

	again := newTestMock()
	require.NoError(t, again.Restore(t.Context(), data))

	restored, err := again.CancelKeyDeletion(keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateDisabled, restored.LifecycleState)
}

// A snapshot taken before etags and the pre-deletion state existed still loads:
// its resources get etags, and its pending keys cancel to ENABLED.
func TestRestoreOfAnOlderSnapshot(t *testing.T) {
	src := newTestMock()
	s := newSecret(t, src, testCompartment, "s", "v")

	_, err := src.ScheduleKeyDeletion(s.KeyID, "", "")
	require.NoError(t, err)

	data, err := src.Snapshot(t.Context(), false)
	require.NoError(t, err)

	var tree any
	require.NoError(t, json.Unmarshal(data, &tree))
	dropFields(tree, "Etag", "StateBeforeDeletion")

	old, err := json.Marshal(tree)
	require.NoError(t, err)
	require.NotContains(t, string(old), "Etag")

	dst := newTestMock()
	require.NoError(t, dst.Restore(t.Context(), old))

	k, err := dst.CancelKeyDeletion(s.KeyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, k.LifecycleState)

	v, err := dst.GetVault(s.VaultID)
	require.NoError(t, err)
	assert.NotEmpty(t, v.Etag)

	kv, err := dst.GetKeyVersion(s.KeyID, k.CurrentKeyVersion)
	require.NoError(t, err)
	assert.NotEmpty(t, kv.Etag)

	sv, err := dst.GetOCISecretVersion(s.ID, 1)
	require.NoError(t, err)
	assert.NotEmpty(t, sv.Etag)
}

func dropFields(node any, names ...string) {
	switch n := node.(type) {
	case map[string]any:
		for _, name := range names {
			delete(n, name)
		}

		for _, child := range n {
			dropFields(child, names...)
		}
	case []any:
		for _, child := range n {
			dropFields(child, names...)
		}
	}
}

// Of several callers holding the same etag, exactly one write goes through.
func TestConcurrentIfMatchAdmitsOneWriter(t *testing.T) {
	t.Parallel()

	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	k, err := m.GetKey(keyID)
	require.NoError(t, err)

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins int
	)

	for range raceGoroutines {
		wg.Add(2)

		go func() {
			defer wg.Done()

			if _, err := m.DisableKey(keyID, k.Etag); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()

		go func() {
			defer wg.Done()

			if _, err := m.ListKeys(testCompartment, k.VaultID); err != nil {
				t.Errorf("ListKeys: %v", err)
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, 1, wins)
	requireState(t, m, keyID, StateDisabled)
}
