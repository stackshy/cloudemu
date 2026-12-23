package keyvault

import (
	"context"
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const msgCorruptBackup = "Backup blob contains invalid or corrupt version."

// certBackup is the BackupCertificate blob: every certificate version with
// the managed secret and key that back it, in their snapshot forms.
type certBackup struct {
	Cert   *certDataSnapshot   `json:"certificate"`
	Secret *secretDataSnapshot `json:"secret,omitempty"`
	Key    *keyDataSnapshot    `json:"key,omitempty"`
}

// BackupCertificate returns an opaque blob capturing every version of a live
// certificate together with its backing secret and key, so a restore brings
// back all three with the same version ids.
func (m *Mock) BackupCertificate(_ context.Context, vault, name string) ([]byte, error) {
	vd := m.vault(vault)

	cd := liveCert(vd.certs, name)
	if cd == nil {
		return nil, errors.Newf(errors.NotFound, "certificate %q not found", name)
	}

	b := certBackup{Cert: snapshotCert(cd)}

	if sd, ok := vd.secrets.Get(name); ok {
		b.Secret = snapshotSecret(sd)
	}

	if kd, ok := vd.keys.Get(name); ok {
		ks, err := snapshotKey(kd)
		if err != nil {
			return nil, errors.Newf(errors.Internal, "back up certificate: %v", err)
		}

		b.Key = ks
	}

	return json.Marshal(b)
}

// RestoreCertificate recreates a certificate and its backing secret and key
// from a BackupCertificate blob, into this vault or another one. A name that
// is already in use, live or soft-deleted, is a conflict.
func (m *Mock) RestoreCertificate(_ context.Context, vault string, backup []byte) (*driver.KVCertificate, error) {
	var b certBackup
	if err := json.Unmarshal(backup, &b); err != nil || !validCertBackup(&b) {
		return nil, errors.New(errors.InvalidArgument, msgCorruptBackup)
	}

	name := b.Cert.Name

	if err := validateObjectName(name); err != nil {
		return nil, err
	}

	vd := m.vault(vault)

	if err := certNameTaken(vd, name); err != nil {
		return nil, err
	}

	b.Cert.DeletedAt, b.Cert.ScheduledPurge = time.Time{}, time.Time{}
	cd := restoreCert(b.Cert)

	kd, err := restoreBackupKey(b.Key)
	if err != nil {
		return nil, err
	}

	if !vd.certs.SetIfAbsent(name, cd) {
		return nil, errors.Newf(errors.AlreadyExists, "certificate %q already exists", name)
	}

	if b.Secret != nil {
		b.Secret.DeletedAt, b.Secret.ScheduledPurge = time.Time{}, time.Time{}
		vd.secrets.Set(name, restoreSecret(b.Secret))
	}

	if kd != nil {
		vd.keys.Set(name, kd)
	}

	v := findCertVersion(cd, "")
	if v == nil {
		v = &cd.versions[len(cd.versions)-1]
	}

	kv := v.toKV(name)

	return &kv, nil
}

// restoreBackupKey rebuilds the certificate's key from a backup, live. A
// backup without a key restores none.
func restoreBackupKey(ks *keyDataSnapshot) (*keyData, error) {
	if ks == nil {
		return nil, nil //nolint:nilnil // no key in the backup is not an error
	}

	ks.DeletedAt, ks.ScheduledPurge = time.Time{}, time.Time{}

	kd, err := restoreKey(ks)
	if err != nil {
		return nil, errors.New(errors.InvalidArgument, msgCorruptBackup)
	}

	return kd, nil
}

// certNameTaken reports the conflict for restoring name into vd: a live or
// soft-deleted certificate, or a secret or key already using the name.
func certNameTaken(vd *vaultData, name string) error {
	if cd, ok := vd.certs.Get(name); ok {
		cd.mu.RLock()
		deleted := !cd.deletedAt.IsZero()
		cd.mu.RUnlock()

		if deleted {
			return errors.Newf(errors.AlreadyExists, "certificate %q is in a deleted but recoverable state", name)
		}

		return errors.Newf(errors.AlreadyExists, "certificate %q already exists", name)
	}

	if _, ok := vd.secrets.Get(name); ok {
		return errors.Newf(errors.AlreadyExists, "secret %q already exists", name)
	}

	if _, ok := vd.keys.Get(name); ok {
		return errors.Newf(errors.AlreadyExists, "key %q already exists", name)
	}

	return nil
}

// validCertBackup reports whether a decoded blob looks like one
// BackupCertificate made: a named certificate with versions that each carry
// an id, a creation time and a DER certificate.
func validCertBackup(b *certBackup) bool {
	if b.Cert == nil || b.Cert.Name == "" || len(b.Cert.Versions) == 0 {
		return false
	}

	for i := range b.Cert.Versions {
		v := &b.Cert.Versions[i]
		if v.VersionID == "" || v.Created.IsZero() || len(v.CER) == 0 {
			return false
		}
	}

	if b.Key != nil && !validKeyBackup(b.Key) {
		return false
	}

	return true
}
