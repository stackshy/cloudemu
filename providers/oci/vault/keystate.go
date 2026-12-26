package vault

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// EnableKey returns a DISABLED key to ENABLED. Under AsyncSettle the key
// reports ENABLING first.
//
//cloudemu:operation workrequest
func (m *Mock) EnableKey(_ context.Context, id, ifMatch string) (*driver.OCIKeyInfo, error) {
	return m.switchKey(id, ifMatch, StateDisabled, StateEnabling, StateEnabled)
}

// DisableKey takes an ENABLED key out of use. Under AsyncSettle the key
// reports DISABLING first.
//
//cloudemu:operation workrequest
func (m *Mock) DisableKey(_ context.Context, id, ifMatch string) (*driver.OCIKeyInfo, error) {
	return m.switchKey(id, ifMatch, StateEnabled, StateDisabling, StateDisabled)
}

// switchKey moves a key from one settled state to another, reporting the
// transient state in between while the settle window lasts.
func (m *Mock) switchKey(id, ifMatch, from, transient, to string) (*driver.OCIKeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyMatchLocked(id, ifMatch)
	if err != nil {
		return nil, err
	}

	// A key can leave PENDING_DELETION while its vault has not.
	if err := m.requireActiveVaultLocked(k.VaultID); err != nil {
		return nil, err
	}

	if state := m.keyStateLocked(k); state != from {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "key %s is %s, not %s", id, state, from)
	}

	m.keySettle.Begin(id, transient, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultKeyStateSettle))

	return m.changeKeyLocked(id, func(k *keyData) { k.LifecycleState = to }), nil
}

// keyStateLocked is the state a key is in now: ENABLING or DISABLING while a
// switch settles, else the stored one.
func (m *Mock) keyStateLocked(k *keyData) string {
	return m.keySettle.State(k.ID, m.opts.Clock.Now(), k.LifecycleState)
}

// requireEnabledKeyLocked reads a key that is about to be used: rotated,
// updated or encrypted under. OCI admits only an ENABLED key there.
func (m *Mock) requireEnabledKeyLocked(id string) (*keyData, error) {
	k, err := m.keyLocked(id)
	if err != nil {
		return nil, err
	}

	if state := m.keyStateLocked(k); state != StateEnabled {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "key %s is %s", id, state)
	}

	return k, nil
}

// requireSettledKeyLocked checks that a key is ENABLED or DISABLED, the states
// a deletion can be scheduled from.
func (m *Mock) requireSettledKeyLocked(k *keyData) error {
	switch state := m.keyStateLocked(k); state {
	case StateEnabled, StateDisabled:
		return nil
	case StatePendingDeletion:
		return cerrors.Newf(cerrors.FailedPrecondition, "key %s is already scheduled for deletion", k.ID)
	default:
		return cerrors.Newf(cerrors.FailedPrecondition, "key %s is %s", k.ID, state)
	}
}

// markKeyPendingLocked moves a key into PENDING_DELETION, remembering the state a
// cancellation restores. A switch still settling is cut short.
func (m *Mock) markKeyPendingLocked(id, when string, withVault bool) *driver.OCIKeyInfo {
	m.keySettle.Clear(id)

	return m.changeKeyLocked(id, func(k *keyData) {
		k.StateBeforeDeletion = k.LifecycleState
		k.LifecycleState = StatePendingDeletion
		k.TimeOfDeletion = when
		k.PendingWithVault = withVault
	})
}

// restoreKey returns a key from PENDING_DELETION to its earlier state.
func restoreKey(k *keyData) {
	k.LifecycleState = k.StateBeforeDeletion
	k.StateBeforeDeletion = ""
	k.TimeOfDeletion = ""
	k.PendingWithVault = false
}

// ScheduleKeyVersionDeletion marks one key version for deletion at the given
// time, which must fall between 7 and 30 days out. The key's current version
// is refused: the key would have nothing left to encrypt with.
//
//cloudemu:operation workrequest
func (m *Mock) ScheduleKeyVersionDeletion(
	_ context.Context, keyID, versionID, at, ifMatch string,
) (*driver.OCIKeyVersionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, kv, err := m.mutableKeyVersionLocked(keyID, versionID, ifMatch)
	if err != nil {
		return nil, err
	}

	if k.CurrentVersion == versionID {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"key version %s is the current version of key %s", versionID, keyID)
	}

	if kv.TimeOfDeletion != "" {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"key version %s is already scheduled for deletion", versionID)
	}

	when, err := m.deletionTime(at, minKeyDeletionDays)
	if err != nil {
		return nil, err
	}

	return m.setVersionDeletionLocked(versionID, when), nil
}

// setVersionDeletionLocked stores when a key version is deleted, "" for never,
// and returns it with its new etag. Callers hold mu and have found the version.
func (m *Mock) setVersionDeletionLocked(id, when string) *driver.OCIKeyVersionInfo {
	var info driver.OCIKeyVersionInfo

	m.keyVersions.Update(id, func(kv *keyVersionData) *keyVersionData {
		kv.TimeOfDeletion = when
		kv.Etag = newEtag()
		info = toKeyVersionInfo(kv)

		return kv
	})

	return &info
}

// CancelKeyVersionDeletion returns a key version scheduled for deletion to
// ENABLED.
//
//cloudemu:operation workrequest
func (m *Mock) CancelKeyVersionDeletion(_ context.Context, keyID, versionID, ifMatch string) (*driver.OCIKeyVersionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, kv, err := m.mutableKeyVersionLocked(keyID, versionID, ifMatch)
	if err != nil {
		return nil, err
	}

	if kv.TimeOfDeletion == "" {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"key version %s is not scheduled for deletion", versionID)
	}

	return m.setVersionDeletionLocked(versionID, ""), nil
}

// mutableKeyVersionLocked reads a key version whose deletion is about to be
// scheduled or canceled, checking ifMatch and that its key is ENABLED or
// DISABLED.
func (m *Mock) mutableKeyVersionLocked(keyID, versionID, ifMatch string) (*keyData, *keyVersionData, error) {
	k, err := m.keyLocked(keyID)
	if err != nil {
		return nil, nil, err
	}

	kv, err := m.keyVersionLocked(keyID, versionID)
	if err != nil {
		return nil, nil, err
	}

	if err := checkEtag(kv.Etag, ifMatch); err != nil {
		return nil, nil, err
	}

	if err := m.requireActiveVaultLocked(k.VaultID); err != nil {
		return nil, nil, err
	}

	return k, kv, m.requireSettledKeyLocked(k)
}

// keyVersionLocked reads one version of a key.
func (m *Mock) keyVersionLocked(keyID, versionID string) (*keyVersionData, error) {
	kv, ok := m.keyVersions.Get(versionID)
	if !ok || kv.KeyID != keyID {
		return nil, cerrors.Newf(cerrors.NotFound, "key version %s not found for key %s", versionID, keyID)
	}

	return kv, nil
}
