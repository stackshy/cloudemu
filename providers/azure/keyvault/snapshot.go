package keyvault

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// keyvaultSnapshot is the full serialized state of the Key Vault mock: every
// vault keyed by name, each with its secrets and keys. The defaultVault's
// stores alias the shared Secrets-driver stores (m.secrets/m.keys); Restore
// re-populates them through m.vault(name), which preserves that aliasing.
type keyvaultSnapshot struct {
	Vaults map[string]*vaultSnapshot `json:"vaults,omitempty"`
	// ARMVaults is the control-plane (Microsoft.KeyVault/vaults) record of each
	// vault. KVVaultInfo is fully exported, so it serializes directly.
	ARMVaults map[string]*driver.KVVaultInfo `json:"armVaults,omitempty"`
	// DeletedVaults are the soft-deleted vaults awaiting recover or purge, with
	// their captured secrets and keys.
	DeletedVaults map[string]*deletedVault `json:"deletedVaults,omitempty"`
}

type vaultSnapshot struct {
	Secrets map[string]*secretDataSnapshot `json:"secrets,omitempty"`
	Keys    map[string]*keyDataSnapshot    `json:"keys,omitempty"`
	Certs   map[string]*certDataSnapshot   `json:"certs,omitempty"`
	// Issuers and Contacts are the certificate issuer/contact configuration.
	Issuers     map[string]*driver.KVCertificateIssuer `json:"issuers,omitempty"`
	Contacts    []driver.KVCertificateContact          `json:"contacts,omitempty"`
	ContactsSet bool                                   `json:"contactsSet,omitempty"`
}

type certDataSnapshot struct {
	Name           string                `json:"name"`
	Versions       []certVersionSnapshot `json:"versions,omitempty"`
	DeletedAt      time.Time             `json:"deletedAt,omitempty"`
	ScheduledPurge time.Time             `json:"scheduledPurge,omitempty"`
	// CancelRequested is the latest create operation's cancellation flag.
	CancelRequested bool `json:"cancelRequested,omitempty"`
}

// certVersionSnapshot mirrors the unexported certVersion.
type certVersionSnapshot struct {
	VersionID   string            `json:"versionId"`
	CER         []byte            `json:"cer,omitempty"`
	Thumbprint  []byte            `json:"thumbprint,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	PolicyRaw   []byte            `json:"policyRaw,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	Enabled     bool              `json:"enabled,omitempty"`
	Expires     int64             `json:"expires,omitempty"`
	NotBefore   int64             `json:"notBefore,omitempty"`
	Created     time.Time         `json:"created,omitempty"`
	Updated     time.Time         `json:"updated,omitempty"`
	Current     bool              `json:"current,omitempty"`
}

func snapshotCert(cd *certData) *certDataSnapshot {
	cs := &certDataSnapshot{
		Name: cd.name, DeletedAt: cd.deletedAt, ScheduledPurge: cd.scheduledPurge, CancelRequested: cd.cancelRequested,
	}

	for i := range cd.versions {
		v := &cd.versions[i]
		cs.Versions = append(cs.Versions, certVersionSnapshot{
			VersionID: v.versionID, CER: copyBytes(v.cer), Thumbprint: copyBytes(v.thumbprint),
			ContentType: v.contentType, PolicyRaw: copyBytes(v.policyRaw), Tags: copyTags(v.tags),
			Enabled: v.enabled, Expires: v.expires, NotBefore: v.notBefore,
			Created: v.created, Updated: v.updated, Current: v.current,
		})
	}

	return cs
}

func restoreCert(cs *certDataSnapshot) *certData {
	cd := &certData{
		name: cs.Name, deletedAt: cs.DeletedAt, scheduledPurge: cs.ScheduledPurge, cancelRequested: cs.CancelRequested,
	}

	for i := range cs.Versions {
		v := &cs.Versions[i]
		cd.versions = append(cd.versions, certVersion{
			versionID: v.VersionID, cer: copyBytes(v.CER), thumbprint: copyBytes(v.Thumbprint),
			contentType: v.ContentType, policyRaw: copyBytes(v.PolicyRaw), tags: copyTags(v.Tags),
			enabled: v.Enabled, expires: v.Expires, notBefore: v.NotBefore,
			created: v.Created, updated: v.Updated, current: v.Current,
		})
	}

	return cd
}

type secretDataSnapshot struct {
	Info           driver.SecretInfo       `json:"info"`
	Versions       []secretVersionSnapshot `json:"versions,omitempty"`
	DeletedAt      time.Time               `json:"deletedAt,omitempty"`
	ScheduledPurge time.Time               `json:"scheduledPurge,omitempty"`
}

// secretVersionSnapshot mirrors the unexported secretVersion, promoting its
// fields so they survive JSON.
type secretVersionSnapshot struct {
	VersionID   string            `json:"versionId"`
	Value       []byte            `json:"value,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	Enabled     bool              `json:"enabled,omitempty"`
	Expires     int64             `json:"expires,omitempty"`
	NotBefore   int64             `json:"notBefore,omitempty"`
	Created     time.Time         `json:"created,omitempty"`
	Updated     time.Time         `json:"updated,omitempty"`
	Current     bool              `json:"current,omitempty"`
	Managed     bool              `json:"managed,omitempty"`
}

type keyDataSnapshot struct {
	Name           string                   `json:"name"`
	Versions       []keyVersionSnapshot     `json:"versions,omitempty"`
	DeletedAt      time.Time                `json:"deletedAt,omitempty"`
	ScheduledPurge time.Time                `json:"scheduledPurge,omitempty"`
	RotationPolicy *driver.KVRotationPolicy `json:"rotationPolicy,omitempty"`
}

// keyVersionSnapshot mirrors the unexported keyVersion. The real private key
// material is serialized in a portable DER form: RSA as PKCS#1, EC as SEC1,
// oct as raw bytes.
type keyVersionSnapshot struct {
	VersionID string            `json:"versionId"`
	Kty       string            `json:"kty,omitempty"`
	Curve     string            `json:"curve,omitempty"`
	KeyOps    []string          `json:"keyOps,omitempty"`
	RSAKey    []byte            `json:"rsaKey,omitempty"`
	ECKey     []byte            `json:"ecKey,omitempty"`
	OctKey    []byte            `json:"octKey,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
	Enabled   bool              `json:"enabled,omitempty"`
	Expires   int64             `json:"expires,omitempty"`
	NotBefore int64             `json:"notBefore,omitempty"`
	Created   time.Time         `json:"created,omitempty"`
	Updated   time.Time         `json:"updated,omitempty"`
	Current   bool              `json:"current,omitempty"`
	Managed   bool              `json:"managed,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every vault's secrets and keys as JSON. IncludeBodies is
// unused: a secret or key without its material cannot be restored usefully, so
// it is always captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := keyvaultSnapshot{Vaults: make(map[string]*vaultSnapshot, m.vaults.Len())}

	for name, vd := range m.vaults.All() {
		vs, err := snapshotVaultData(vd)
		if err != nil {
			return nil, err
		}

		snap.Vaults[name] = vs
	}

	if m.armVaults.Len() > 0 {
		snap.ARMVaults = make(map[string]*driver.KVVaultInfo, m.armVaults.Len())
		for name, info := range m.armVaults.All() {
			snap.ARMVaults[name] = cloneVaultInfo(info)
		}
	}

	if m.deletedVaults.Len() > 0 {
		snap.DeletedVaults = make(map[string]*deletedVault, m.deletedVaults.Len())
		for name, dv := range m.deletedVaults.All() {
			snap.DeletedVaults[name] = cloneDeletedVault(dv)
		}
	}

	return snapshot.Encoded(snap)
}

// snapshotVaultData captures one vault's secrets and keys.
func snapshotVaultData(vd *vaultData) (*vaultSnapshot, error) {
	vs := &vaultSnapshot{
		Secrets: make(map[string]*secretDataSnapshot, vd.secrets.Len()),
		Keys:    make(map[string]*keyDataSnapshot, vd.keys.Len()),
		Certs:   make(map[string]*certDataSnapshot, vd.certs.Len()),
	}

	for cName, cd := range vd.certs.All() {
		vs.Certs[cName] = snapshotCert(cd)
	}

	for iName, in := range vd.issuers.All() {
		if vs.Issuers == nil {
			vs.Issuers = map[string]*driver.KVCertificateIssuer{}
		}

		vs.Issuers[iName] = in.Clone()
	}

	if cp, ok := vd.contacts.Get(contactsKey); ok {
		vs.Contacts, vs.ContactsSet = append([]driver.KVCertificateContact(nil), *cp...), true
	}

	for sName, sd := range vd.secrets.All() {
		vs.Secrets[sName] = snapshotSecret(sd)
	}

	for kName, kd := range vd.keys.All() {
		ks, err := snapshotKey(kd)
		if err != nil {
			return nil, err
		}

		vs.Keys[kName] = ks
	}

	return vs, nil
}

// restoreVaultData loads a captured vault's secrets and keys into vd.
func restoreVaultData(vd *vaultData, vs *vaultSnapshot) error {
	for name, cs := range vs.Certs {
		vd.certs.Set(name, restoreCert(cs))
	}

	for name, in := range vs.Issuers {
		vd.issuers.Set(name, in.Clone())
	}

	if vs.ContactsSet {
		cp := append([]driver.KVCertificateContact{}, vs.Contacts...)
		vd.contacts.Set(contactsKey, &cp)
	}

	for name, ss := range vs.Secrets {
		vd.secrets.Set(name, restoreSecret(ss))
	}

	for name, ks := range vs.Keys {
		kd, err := restoreKey(ks)
		if err != nil {
			return err
		}

		vd.keys.Set(name, kd)
	}

	return nil
}

func snapshotSecret(sd *secretData) *secretDataSnapshot {
	ss := &secretDataSnapshot{
		Info: sd.info, DeletedAt: sd.deletedAt, ScheduledPurge: sd.scheduledPurge,
	}

	for i := range sd.versions {
		v := &sd.versions[i]
		ss.Versions = append(ss.Versions, secretVersionSnapshot{
			VersionID: v.versionID, Value: copyBytes(v.value), ContentType: v.contentType,
			Tags: copyTags(v.tags), Enabled: v.enabled, Expires: v.expires, NotBefore: v.notBefore,
			Created: v.created, Updated: v.updated, Current: v.current, Managed: v.managed,
		})
	}

	return ss
}

func snapshotKey(kd *keyData) (*keyDataSnapshot, error) {
	ks := &keyDataSnapshot{
		Name: kd.name, DeletedAt: kd.deletedAt, ScheduledPurge: kd.scheduledPurge,
		RotationPolicy: kd.rotationPolicy,
	}

	for i := range kd.versions {
		v := &kd.versions[i]

		kvs := keyVersionSnapshot{
			VersionID: v.versionID, Kty: v.kty, Curve: v.curve, KeyOps: v.keyOps,
			OctKey: copyBytes(v.octKey), Tags: copyTags(v.tags), Enabled: v.enabled,
			Expires: v.expires, NotBefore: v.notBefore, Created: v.created, Updated: v.updated,
			Current: v.current, Managed: v.managed,
		}

		if v.rsaKey != nil {
			kvs.RSAKey = x509.MarshalPKCS1PrivateKey(v.rsaKey)
		}

		if v.ecKey != nil {
			der, err := x509.MarshalECPrivateKey(v.ecKey)
			if err != nil {
				return nil, fmt.Errorf("keyvault: marshal EC key %q: %w", kd.name, err)
			}

			kvs.ECKey = der
		}

		ks.Versions = append(ks.Versions, kvs)
	}

	return ks, nil
}

// Restore rebuilds every vault's secrets and keys under their original names and
// version ids. The default vault is repopulated through m.vault(defaultVault),
// which returns the aliased shared stores so the portable Secrets driver sees
// the restored secrets.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap keyvaultSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("keyvault: parse snapshot: %w", err)
	}

	for vaultName, vs := range snap.Vaults {
		if err := restoreVaultData(m.vault(vaultName), vs); err != nil {
			return err
		}
	}

	for name, info := range snap.ARMVaults {
		m.armVaults.Set(name, fillRestored(info))
	}

	for name, dv := range snap.DeletedVaults {
		restored := *dv
		restored.Info = fillRestored(dv.Info)
		m.deletedVaults.Set(name, &restored)
	}

	return nil
}

func restoreSecret(ss *secretDataSnapshot) *secretData {
	sd := &secretData{
		info: ss.Info, deletedAt: ss.DeletedAt, scheduledPurge: ss.ScheduledPurge,
	}

	for i := range ss.Versions {
		v := &ss.Versions[i]
		sd.versions = append(sd.versions, secretVersion{
			versionID: v.VersionID, value: copyBytes(v.Value), contentType: v.ContentType,
			tags: copyTags(v.Tags), enabled: v.Enabled, expires: v.Expires, notBefore: v.NotBefore,
			created: v.Created, updated: v.Updated, current: v.Current, managed: v.Managed,
		})
	}

	return sd
}

func restoreKey(ks *keyDataSnapshot) (*keyData, error) {
	kd := &keyData{
		name: ks.Name, deletedAt: ks.DeletedAt, scheduledPurge: ks.ScheduledPurge,
		rotationPolicy: ks.RotationPolicy,
	}

	for i := range ks.Versions {
		v := &ks.Versions[i]

		kv := keyVersion{
			versionID: v.VersionID, kty: v.Kty, curve: v.Curve, keyOps: v.KeyOps,
			octKey: copyBytes(v.OctKey), tags: copyTags(v.Tags), enabled: v.Enabled,
			expires: v.Expires, notBefore: v.NotBefore, created: v.Created, updated: v.Updated,
			current: v.Current, managed: v.Managed,
		}

		if len(v.RSAKey) > 0 {
			key, err := x509.ParsePKCS1PrivateKey(v.RSAKey)
			if err != nil {
				return nil, fmt.Errorf("keyvault: parse RSA key %q: %w", ks.Name, err)
			}

			kv.rsaKey = key
		}

		if len(v.ECKey) > 0 {
			key, err := x509.ParseECPrivateKey(v.ECKey)
			if err != nil {
				return nil, fmt.Errorf("keyvault: parse EC key %q: %w", ks.Name, err)
			}

			kv.ecKey = key
		}

		kd.versions = append(kd.versions, kv)
	}

	return kd, nil
}
