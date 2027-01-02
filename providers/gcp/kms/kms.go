// Package kms is the in-memory Cloud KMS (cloudkms.googleapis.com v1) mock:
// key rings, crypto keys and crypto-key versions, plus each version's real key
// material (AES and HMAC secrets, RSA/EC/Ed25519 private keys as PKCS#8 DER).
// All state lives in memstores and is Snapshottable, so serve --persist keeps
// keys and old ciphertexts stay decryptable across a restart.
package kms

import (
	"context"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

var _ driver.CloudKMS = (*Mock)(nil)

// cryptoKey is the stored record of a crypto key: what a read returns plus the
// version counters.
type cryptoKey struct {
	driver.GCPCryptoKey
	PrimaryID   string
	NextVersion int
}

// keyVersion is the stored record of a crypto key version with its key
// material. Secret is the AES or HMAC key; PrivateKey is a PKCS#8 DER private
// key for asymmetric algorithms. Both are generated on first data-plane use.
type keyVersion struct {
	driver.GCPKeyVersion
	Secret     []byte `json:",omitempty"`
	PrivateKey []byte `json:",omitempty"`
}

// Mock is the Cloud KMS state.
type Mock struct {
	mu       sync.Mutex
	clock    config.Clock
	keyRings *memstore.Store[driver.GCPKeyRing]
	keys     *memstore.Store[cryptoKey]
	versions *memstore.Store[keyVersion]
	autokeys *memstore.Store[driver.GCPAutokeyConfig] // set ones, by config name
	ancestry Ancestry
	// projectExists checks a key project; nil accepts any.
	projectExists func(ctx context.Context, idOrNumber string) bool

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty Cloud KMS mock using opts.Clock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		clock:    opts.Clock,
		keyRings: memstore.New[driver.GCPKeyRing](counted),
		keys:     memstore.New[cryptoKey](counted),
		versions: memstore.New[keyVersion](counted),
		autokeys: memstore.New[driver.GCPAutokeyConfig](counted),
	}
}

func invalid(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

func notFound(kind, name string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %s not found", kind, name)
}

// CreateKeyRing creates ref's key ring.
func (m *Mock) CreateKeyRing(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPKeyRing, error) {
	if err := checkID("keyRingId", ref.KeyRing); err != nil {
		return driver.GCPKeyRing{}, err
	}

	kr := driver.GCPKeyRing{Name: ref.RingName(), CreateTime: m.clock.Now()}
	if !m.keyRings.SetIfAbsent(kr.Name, kr) {
		return driver.GCPKeyRing{}, cerrors.Newf(cerrors.AlreadyExists, "KeyRing %s already exists", kr.Name)
	}

	return kr, nil
}

// GetKeyRing returns ref's key ring.
func (m *Mock) GetKeyRing(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPKeyRing, error) {
	kr, ok := m.keyRings.Get(ref.RingName())
	if !ok {
		return driver.GCPKeyRing{}, notFound("KeyRing", ref.KeyRing)
	}

	return kr, nil
}

// ListKeyRings returns the key rings of ref's project and location by name.
func (m *Mock) ListKeyRings(_ context.Context, ref *driver.GCPKeyRef) ([]driver.GCPKeyRing, error) {
	prefix := strings.TrimSuffix(ref.RingName(), ref.KeyRing)

	return sortedByName(m.keyRings.Filter(func(k string, _ driver.GCPKeyRing) bool {
		return strings.HasPrefix(k, prefix)
	})), nil
}

func sortedByName[V any](in map[string]V) []V {
	names := make([]string, 0, len(in))
	for k := range in {
		names = append(names, k)
	}

	sort.Strings(names)

	out := make([]V, 0, len(names))
	for _, k := range names {
		out = append(out, in[k])
	}

	return out
}

// withPrimary returns a read copy of ck with Primary filled. Callers hold m.mu.
func (m *Mock) withPrimary(in *cryptoKey) driver.GCPCryptoKey {
	ck := in.GCPCryptoKey
	ck.Labels = maps.Clone(ck.Labels)
	ck.Primary = nil

	if in.PrimaryID != "" {
		if v, ok := m.versions.Get(versionName(ck.Name, in.PrimaryID)); ok {
			primary := readVersion(ck.Name, &v)
			ck.Primary = &primary
		}
	}

	return ck
}

// CreateCryptoKey creates a crypto key under ref's ring. Unless
// SkipInitialVersion or ImportOnly is set, version 1 is created ENABLED (and
// made primary for ENCRYPT_DECRYPT), matching real Cloud KMS.
func (m *Mock) CreateCryptoKey(_ context.Context, ref *driver.GCPKeyRef, cfg *driver.GCPKeyConfig) (driver.GCPCryptoKey, error) {
	now := m.clock.Now()

	cfg, err := resolveKeyConfig(cfg, now)
	if err != nil {
		return driver.GCPCryptoKey{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.keyRings.Has(ref.RingName()) {
		return driver.GCPCryptoKey{}, notFound("KeyRing", ref.KeyRing)
	}

	name := ref.RingName() + "/cryptoKeys/" + cfg.ID

	if m.keys.Has(name) {
		return driver.GCPCryptoKey{}, cerrors.Newf(cerrors.AlreadyExists, "CryptoKey %s already exists", name)
	}

	ck := cryptoKey{GCPCryptoKey: driver.GCPCryptoKey{
		Name: name, Purpose: cfg.Purpose, CreateTime: now,
		RotationPeriod: cfg.RotationPeriod, NextRotationTime: cfg.NextRotationTime,
		ProtectionLevel: cfg.ProtectionLevel, Algorithm: cfg.Algorithm,
		Labels: maps.Clone(cfg.Labels), ImportOnly: cfg.ImportOnly,
		DestroyScheduledDuration: cfg.DestroyScheduledDuration,
		CryptoKeyBackend:         cfg.CryptoKeyBackend,
	}, NextVersion: 1}

	// nextRotationTime is derived from the rotation period when a rotation is
	// configured but the caller left the timestamp unset.
	if ck.RotationPeriod != "" && ck.NextRotationTime == "" {
		if d, ok := driver.ParseGCPDuration(ck.RotationPeriod); ok {
			ck.NextRotationTime = formatTime(now.Add(d))
		}
	}

	if !cfg.SkipInitialVersion && !cfg.ImportOnly {
		v := m.newVersion(&ck, now, driver.GCPStateEnabled)
		if ck.Purpose == driver.GCPPurposeEncryptDecrypt {
			ck.PrimaryID = v.ID
		}
	}

	m.keys.Set(name, ck)

	return m.withPrimary(&ck), nil
}

func (m *Mock) findKey(ref *driver.GCPKeyRef) (cryptoKey, error) {
	ck, ok := m.keys.Get(ref.KeyName())
	if !ok {
		if !m.keyRings.Has(ref.RingName()) {
			return cryptoKey{}, notFound("KeyRing", ref.KeyRing)
		}

		return cryptoKey{}, notFound("CryptoKey", ref.CryptoKey)
	}

	return ck, nil
}

// GetCryptoKey returns ref's crypto key.
func (m *Mock) GetCryptoKey(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPCryptoKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return driver.GCPCryptoKey{}, err
	}

	return m.withPrimary(&ck), nil
}

// ListCryptoKeys returns the crypto keys of ref's ring by name.
func (m *Mock) ListCryptoKeys(_ context.Context, ref *driver.GCPKeyRef) ([]driver.GCPCryptoKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.keyRings.Has(ref.RingName()) {
		return nil, notFound("KeyRing", ref.KeyRing)
	}

	prefix := ref.RingName() + "/cryptoKeys/"
	keys := sortedByName(m.keys.Filter(func(k string, _ cryptoKey) bool { return strings.HasPrefix(k, prefix) }))

	out := make([]driver.GCPCryptoKey, 0, len(keys))
	for i := range keys {
		out = append(out, m.withPrimary(&keys[i]))
	}

	return out, nil
}

// UpdateCryptoKey applies p to ref's crypto key.
func (m *Mock) UpdateCryptoKey(_ context.Context, ref *driver.GCPKeyRef, p *driver.GCPKeyPatch) (driver.GCPCryptoKey, error) {
	if err := checkKeyPatch(p, m.clock.Now()); err != nil {
		return driver.GCPCryptoKey{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return driver.GCPCryptoKey{}, err
	}

	if p.Labels != nil {
		ck.Labels = maps.Clone(*p.Labels)
	}

	for dst, src := range map[*string]*string{
		&ck.RotationPeriod: p.RotationPeriod, &ck.NextRotationTime: p.NextRotationTime,
		&ck.ProtectionLevel: p.ProtectionLevel, &ck.Algorithm: p.Algorithm,
	} {
		if src != nil {
			*dst = *src
		}
	}

	if p.RotationPeriod != nil || p.NextRotationTime != nil {
		if err := checkRotation(ck.Purpose, ck.RotationPeriod, ck.NextRotationTime); err != nil {
			return driver.GCPCryptoKey{}, err
		}
	}

	m.keys.Set(ck.Name, ck)

	return m.withPrimary(&ck), nil
}

// newVersion stores a fresh version of ck (advancing ck.NextVersion; the
// caller stores ck). Callers hold m.mu.
func (m *Mock) newVersion(ck *cryptoKey, now time.Time, state string) keyVersion {
	v := keyVersion{GCPKeyVersion: driver.GCPKeyVersion{
		ID: strconv.Itoa(ck.NextVersion), State: state,
		ProtectionLevel: ck.ProtectionLevel, Algorithm: ck.Algorithm, CreateTime: now,
	}}
	ck.NextVersion++
	m.versions.Set(versionName(ck.Name, v.ID), v)

	return v
}

// formatTime formats t as the UTC timestamp Cloud KMS emits.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}
