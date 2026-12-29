package vault

import (
	"context"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Key protection modes.
const (
	ProtectionModeHSM      = "HSM"
	ProtectionModeSoftware = "SOFTWARE"
)

// Key algorithms.
const (
	AlgorithmAES   = "AES"
	AlgorithmRSA   = "RSA"
	AlgorithmECDSA = "ECDSA"
)

// Permitted key lengths in bytes, per algorithm.
//
//nolint:gochecknoglobals // a lookup table, read-only after init.
var keyLengths = map[string][]int{
	AlgorithmAES:   {16, 24, 32},
	AlgorithmRSA:   {256, 384, 512},
	AlgorithmECDSA: {32, 48, 66},
}

type keyData struct {
	ID             string
	VaultID        string
	DisplayName    string
	Shape          driver.OCIKeyShape
	ProtectionMode string
	LifecycleState string
	TimeCreated    string
	TimeOfDeletion string
	CurrentVersion string
	// StateBeforeDeletion is the state canceling a scheduled deletion restores.
	StateBeforeDeletion string
	// PendingWithVault marks a key its vault's scheduled deletion moved, so
	// canceling the vault's deletion restores exactly those keys.
	PendingWithVault bool
	Etag             string
	Scope            scope.Scope
	FreeformTags     map[string]string
}

type keyVersionData struct {
	ID          string
	KeyID       string
	VaultID     string
	TimeCreated string
	// TimeOfDeletion is set while the version is PENDING_DELETION.
	TimeOfDeletion string
	Etag           string
	Scope          scope.Scope
	// Material is the key itself: raw bytes for AES, PKCS#8 DER for RSA and
	// ECDSA. It is persisted but never reported and never changes once set.
	Material []byte
}

// CreateKey creates a master encryption key in a vault, along with its first
// key version.
//
//cloudemu:operation workrequest
func (m *Mock) CreateKey(_ context.Context, spec *driver.OCIKeySpec) (*driver.OCIKeyInfo, error) {
	if err := checkSupported(spec.Unsupported); err != nil {
		return nil, err
	}

	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	if spec.Shape == (driver.OCIKeyShape{}) {
		return nil, required("keyShape")
	}

	m.mu.RLock()
	_, err := m.checkKeySpecLocked(spec)
	m.mu.RUnlock()

	if err != nil {
		return nil, err
	}

	material, err := newMaterial(spec.Shape)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// The vault may have changed while the material was generated.
	mode, err := m.checkKeySpecLocked(spec)
	if err != nil {
		return nil, err
	}

	k := m.newKeyLocked(spec, mode, material)

	info := m.toKeyInfo(k)

	return &info, nil
}

// checkKeySpecLocked validates a key to create, fills in the vault when spec
// names none, and returns the protection mode the key is stored under.
func (m *Mock) checkKeySpecLocked(spec *driver.OCIKeySpec) (string, error) {
	if spec.DisplayName == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "displayName is required")
	}

	if spec.VaultID == "" {
		id, err := m.soleVaultLocked()
		if err != nil {
			return "", err
		}

		spec.VaultID = id
	}

	if err := m.requireActiveVaultLocked(spec.VaultID); err != nil {
		return "", err
	}

	mode, err := protectionMode(spec.ProtectionMode)
	if err != nil {
		return "", err
	}

	return mode, validateShape(spec.Shape)
}

// newKeyLocked stores a key built from spec and mints its first version, which
// holds material.
func (m *Mock) newKeyLocked(spec *driver.OCIKeySpec, mode string, material []byte) *keyData {
	id := m.newOCID(typeKey)
	k := &keyData{
		ID:             id,
		VaultID:        spec.VaultID,
		DisplayName:    spec.DisplayName,
		Shape:          spec.Shape,
		ProtectionMode: mode,
		LifecycleState: StateEnabled,
		TimeCreated:    m.now(),
		Etag:           newEtag(),
		Scope:          scope.Scope{Compartment: m.compartmentOr(spec.CompartmentID)},
		FreeformTags:   copyTags(spec.FreeformTags),
	}

	k.CurrentVersion = m.newKeyVersionLocked(k, material).ID
	m.keys.Set(id, k)

	return k
}

// newKeyVersionLocked mints a version of k. The caller points the key at it.
func (m *Mock) newKeyVersionLocked(k *keyData, material []byte) *keyVersionData {
	kv := &keyVersionData{
		ID:          m.newOCID(typeKeyVersion),
		KeyID:       k.ID,
		VaultID:     k.VaultID,
		TimeCreated: m.now(),
		Etag:        newEtag(),
		Scope:       k.Scope,
		Material:    material,
	}

	m.keyVersions.Set(kv.ID, kv)

	return kv
}

// GetKey returns a key by OCID.
func (m *Mock) GetKey(_ context.Context, id string) (*driver.OCIKeyInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	k, err := m.keyLocked(id)
	if err != nil {
		return nil, err
	}

	info := m.toKeyInfo(k)

	return &info, nil
}

// ListKeys returns the keys of one vault in a compartment, ordered by OCID.
func (m *Mock) ListKeys(_ context.Context, compartmentID, vaultID string) ([]driver.OCIKeyInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Real OCI lists the keys of the vault whose endpoint was called, pending
	// or not. With no vault named, resolve it as CreateKey does.
	if vaultID == "" {
		id, err := m.soleVaultLocked()
		if err != nil {
			return nil, err
		}

		vaultID = id
	}

	filter := scope.Scope{Compartment: compartmentID}
	out := make([]driver.OCIKeyInfo, 0, m.keys.Len())

	for _, k := range m.keys.SortedValues() {
		if !k.Scope.Matches(filter) || k.VaultID != vaultID {
			continue
		}

		out = append(out, m.toKeyInfo(k))
	}

	return out, nil
}

// UpdateKey replaces a key's display name and freeform tags. Per the SDK's
// UpdateKey, the key must be ENABLED. An update that changes nothing is also
// accepted on a DISABLED key, and leaves it as it is: Terraform's oracle/oci
// provider sends UpdateKey before EnableKey even when only the state changes.
//
//cloudemu:operation workrequest
func (m *Mock) UpdateKey(_ context.Context, id string, upd driver.OCIVaultUpdate) (*driver.OCIKeyInfo, error) {
	if err := checkSupported(upd.Unsupported); err != nil {
		return nil, err
	}

	if upd.KeyShape != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "keyShape cannot be changed after a key is created")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyMatchLocked(id, upd.IfMatch)
	if err != nil {
		return nil, err
	}

	if m.keyStateLocked(k) == StateDisabled && !changesKey(&upd, k) {
		info := m.toKeyInfo(k)

		return &info, nil
	}

	if _, err := m.requireEnabledKeyLocked(id); err != nil {
		return nil, err
	}

	return m.changeKeyLocked(id, func(k *keyData) {
		if upd.DisplayName != nil {
			k.DisplayName = *upd.DisplayName
		}

		if upd.FreeformTags != nil {
			k.FreeformTags = copyTags(upd.FreeformTags)
		}
	}), nil
}

// changeKeyLocked edits the key stored under id, gives it a new etag and
// returns it. Callers hold mu and have found the key.
func (m *Mock) changeKeyLocked(id string, fn func(*keyData)) *driver.OCIKeyInfo {
	var info driver.OCIKeyInfo

	m.keys.Update(id, func(k *keyData) *keyData {
		fn(k)
		k.Etag = newEtag()
		info = m.toKeyInfo(k)

		return k
	})

	return &info
}

// changesKey reports whether the update would alter the key.
func changesKey(upd *driver.OCIVaultUpdate, k *keyData) bool {
	return (upd.DisplayName != nil && *upd.DisplayName != k.DisplayName) ||
		(upd.FreeformTags != nil && !maps.Equal(upd.FreeformTags, k.FreeformTags))
}

// ScheduleKeyDeletion marks a key for deletion at the given time, which must
// fall between 7 and 30 days out.
//
//cloudemu:operation workrequest
func (m *Mock) ScheduleKeyDeletion(_ context.Context, id, at, ifMatch string) (*driver.OCIKeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyMatchLocked(id, ifMatch)
	if err != nil {
		return nil, err
	}

	when, err := m.deletionTime(at, minKeyDeletionDays)
	if err != nil {
		return nil, err
	}

	if err := m.requireSettledKeyLocked(k); err != nil {
		return nil, err
	}

	return m.markKeyPendingLocked(id, when, false), nil
}

// CancelKeyDeletion returns a key scheduled for deletion to the state it was
// in before, ENABLED or DISABLED.
//
//cloudemu:operation workrequest
func (m *Mock) CancelKeyDeletion(_ context.Context, id, ifMatch string) (*driver.OCIKeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyMatchLocked(id, ifMatch)
	if err != nil {
		return nil, err
	}

	if k.LifecycleState != StatePendingDeletion {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "key %s is not scheduled for deletion", id)
	}

	return m.changeKeyLocked(id, restoreKey), nil
}

// ChangeKeyCompartment moves a key to another compartment and returns the
// key's new etag.
//
//cloudemu:operation workrequest
//nolint:dupl // keys and vaults move alike but are records of different types.
func (m *Mock) ChangeKeyCompartment(_ context.Context, id, compartmentID, ifMatch string) (string, error) {
	if err := ocierr.RequireCompartment(compartmentID); err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyLocked(id)
	if err != nil {
		return "", err
	}

	if err := checkEtag(k.Etag, ifMatch); err != nil {
		return "", err
	}

	return m.changeKeyLocked(id, func(k *keyData) { k.Scope = scope.Scope{Compartment: compartmentID} }).Etag, nil
}

// CreateKeyVersion rotates a key: it mints a new version and makes it the
// key's current one. Earlier versions stay readable, as in real OCI.
//
//cloudemu:operation workrequest
func (m *Mock) CreateKeyVersion(_ context.Context, keyID string) (*driver.OCIKeyVersionInfo, error) {
	shape, err := m.rotatableShape(keyID)
	if err != nil {
		return nil, err
	}

	material, err := newMaterial(shape)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.requireEnabledKeyLocked(keyID)
	if err != nil {
		return nil, err
	}

	kv := m.newKeyVersionLocked(k, material)
	m.changeKeyLocked(keyID, func(k *keyData) { k.CurrentVersion = kv.ID })

	info := toKeyVersionInfo(kv)

	return &info, nil
}

// rotatableShape is the shape of a key about to be rotated, which must be
// ENABLED.
func (m *Mock) rotatableShape(keyID string) (driver.OCIKeyShape, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	k, err := m.requireEnabledKeyLocked(keyID)
	if err != nil {
		return driver.OCIKeyShape{}, err
	}

	return k.Shape, nil
}

// GetKeyVersion returns one version of a key.
func (m *Mock) GetKeyVersion(_ context.Context, keyID, versionID string) (*driver.OCIKeyVersionInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, err := m.keyLocked(keyID); err != nil {
		return nil, err
	}

	kv, err := m.keyVersionLocked(keyID, versionID)
	if err != nil {
		return nil, err
	}

	info := toKeyVersionInfo(kv)

	return &info, nil
}

// ListKeyVersions returns every version of a key, oldest first. Real OCI takes
// no compartmentId here — the key already names one.
func (m *Mock) ListKeyVersions(_ context.Context, keyID string) ([]driver.OCIKeyVersionInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, err := m.keyLocked(keyID); err != nil {
		return nil, err
	}

	out := make([]driver.OCIKeyVersionInfo, 0, m.keyVersions.Len())

	for _, kv := range m.keyVersions.SortedValues() {
		if kv.KeyID != keyID {
			continue
		}

		out = append(out, toKeyVersionInfo(kv))
	}

	return out, nil
}

// enabledKeyLocked reads a key a secret can be encrypted under: one in vaultID
// and ENABLED.
func (m *Mock) enabledKeyLocked(keyID, vaultID string) error {
	k, err := m.keyLocked(keyID)
	if err != nil {
		return err
	}

	if k.VaultID != vaultID {
		return cerrors.Newf(cerrors.InvalidArgument, "key %s does not belong to vault %s", keyID, vaultID)
	}

	_, err = m.requireEnabledKeyLocked(keyID)

	return err
}

// KeyVaultID returns the vault that holds a key.
//
//cloudemu:nointercept a routing lookup before the intercepted crypto call; no OCI operation
func (m *Mock) KeyVaultID(_ context.Context, id string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	k, err := m.keyLocked(id)
	if err != nil {
		return "", false
	}

	return k.VaultID, true
}

// CheckKeyEndpoint refuses a key of another vault than the one label names.
//
//cloudemu:nointercept a check before the intercepted crypto call; no OCI operation
func (m *Mock) CheckKeyEndpoint(ctx context.Context, keyID, label string) error {
	keyVault, found := m.KeyVaultID(ctx, keyID)
	if !found {
		return nil
	}

	if vaultID, ok := m.VaultIDByLabel(ctx, label); !ok || vaultID != keyVault {
		return cerrors.Newf(cerrors.NotFound, "key %s not found in the vault this endpoint serves", keyID)
	}

	return nil
}

// keyLocked reads a key, reporting OCI's not-found for an unknown OCID.
func (m *Mock) keyLocked(id string) (*keyData, error) {
	k, ok := m.keys.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "key %s not found", id)
	}

	return k, nil
}

// protectionMode validates the mode a key is stored under.
func protectionMode(mode string) (string, error) {
	switch mode {
	case "":
		return ProtectionModeHSM, nil
	case ProtectionModeHSM, ProtectionModeSoftware:
		return mode, nil
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"protectionMode %q is not one of %s, %s", mode, ProtectionModeHSM, ProtectionModeSoftware)
	}
}

// validateShape checks a key's algorithm, length and curve.
func validateShape(shape driver.OCIKeyShape) error {
	lengths, ok := keyLengths[shape.Algorithm]
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument,
			"keyShape.algorithm %q is not one of %s, %s, %s",
			shape.Algorithm, AlgorithmAES, AlgorithmRSA, AlgorithmECDSA)
	}

	if !slices.Contains(lengths, shape.Length) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"keyShape.length %d is not one of %v for algorithm %s", shape.Length, lengths, shape.Algorithm)
	}

	if shape.Algorithm == AlgorithmECDSA && shape.CurveID == "" {
		return cerrors.New(cerrors.InvalidArgument, "keyShape.curveId is required for an ECDSA key")
	}

	if curve := curveOfLength[shape.Length]; shape.Algorithm == AlgorithmECDSA && shape.CurveID != curve {
		return cerrors.Newf(cerrors.InvalidArgument,
			"keyShape.curveId %q is not %s, the curve of a %d-byte ECDSA key", shape.CurveID, curve, shape.Length)
	}

	if shape.Algorithm != AlgorithmECDSA && shape.CurveID != "" {
		return cerrors.Newf(cerrors.InvalidArgument, "keyShape.curveId does not apply to a %s key", shape.Algorithm)
	}

	return nil
}

func (m *Mock) toKeyInfo(k *keyData) driver.OCIKeyInfo {
	return driver.OCIKeyInfo{
		ID:                k.ID,
		CompartmentID:     k.Scope.Compartment,
		VaultID:           k.VaultID,
		DisplayName:       k.DisplayName,
		Shape:             k.Shape,
		ProtectionMode:    k.ProtectionMode,
		LifecycleState:    m.keyStateLocked(k),
		CurrentKeyVersion: k.CurrentVersion,
		TimeCreated:       k.TimeCreated,
		TimeOfDeletion:    k.TimeOfDeletion,
		Etag:              k.Etag,
		FreeformTags:      copyTags(k.FreeformTags),
	}
}

func toKeyVersionInfo(kv *keyVersionData) driver.OCIKeyVersionInfo {
	state := StateEnabled
	if kv.TimeOfDeletion != "" {
		state = StatePendingDeletion
	}

	return driver.OCIKeyVersionInfo{
		ID:             kv.ID,
		KeyID:          kv.KeyID,
		VaultID:        kv.VaultID,
		CompartmentID:  kv.Scope.Compartment,
		LifecycleState: state,
		TimeCreated:    kv.TimeCreated,
		TimeOfDeletion: kv.TimeOfDeletion,
		Etag:           kv.Etag,
	}
}
