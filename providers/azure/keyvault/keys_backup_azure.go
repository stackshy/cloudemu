package keyvault

import (
	"context"
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// BackupKey returns an opaque blob capturing every version of a live key with
// its key material. The blob is the key's snapshot form, so it round-trips
// through RestoreKey with the same version ids.
func (m *Mock) BackupKey(_ context.Context, vault, name string) ([]byte, error) {
	kd := liveKey(m.vault(vault).keys, name)
	if kd == nil {
		return nil, errors.Newf(errors.NotFound, "key %q not found", name)
	}

	ks, err := snapshotKey(kd)
	if err != nil {
		return nil, errors.Newf(errors.Internal, "back up key: %v", err)
	}

	return json.Marshal(ks)
}

// RestoreKey recreates a key from a BackupKey blob. A name that is already in
// the vault, live or soft-deleted, is a conflict.
func (m *Mock) RestoreKey(_ context.Context, vault string, backup []byte) (*driver.KVKey, error) {
	var ks keyDataSnapshot
	if err := json.Unmarshal(backup, &ks); err != nil || !validKeyBackup(&ks) {
		return nil, errors.New(errors.InvalidArgument, "invalid key backup blob")
	}

	if err := validateObjectName(ks.Name); err != nil {
		return nil, err
	}

	ks.DeletedAt, ks.ScheduledPurge = time.Time{}, time.Time{}

	kd, err := restoreKey(&ks)
	if err != nil {
		return nil, errors.New(errors.InvalidArgument, "invalid key backup blob")
	}

	for i := range kd.versions {
		kd.versions[i].managed = false
	}

	if !m.vault(vault).keys.SetIfAbsent(ks.Name, kd) {
		return nil, errors.Newf(errors.AlreadyExists, "key %q already exists", ks.Name)
	}

	v := findKeyVersion(kd, "")
	if v == nil {
		v = &kd.versions[len(kd.versions)-1]
	}

	kv := toKVKey(ks.Name, v)

	return &kv, nil
}

// validKeyBackup reports whether a decoded blob looks like one BackupKey made:
// a name, at least one version, and for every version an id, a creation time
// and key material that matches its key type. A hand-made or truncated blob
// fails, as a blob Key Vault did not produce does in the real service.
func validKeyBackup(ks *keyDataSnapshot) bool {
	if ks.Name == "" || len(ks.Versions) == 0 {
		return false
	}

	for i := range ks.Versions {
		v := &ks.Versions[i]
		if v.VersionID == "" || v.Created.IsZero() || !keyMaterialMatches(v) {
			return false
		}
	}

	return true
}

func keyMaterialMatches(v *keyVersionSnapshot) bool {
	switch v.Kty {
	case ktyRSA, ktyRSAHSM:
		return len(v.RSAKey) > 0
	case ktyEC, ktyECHSM:
		return len(v.ECKey) > 0
	case ktyOct, ktyOctHSM:
		return len(v.OctKey) > 0
	default:
		return false
	}
}
