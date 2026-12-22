package vault

import (
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

// KeyShape is the algorithm and size of a master encryption key.
type KeyShape struct {
	Algorithm string
	Length    int
	// CurveID names the curve an ECDSA key uses; empty for AES and RSA.
	CurveID string
}

// KeySpec describes a master encryption key to create.
type KeySpec struct {
	CompartmentID string
	VaultID       string
	DisplayName   string
	Shape         KeyShape
	// ProtectionMode is HSM or SOFTWARE; empty means HSM, OCI's default.
	ProtectionMode string
	FreeformTags   map[string]string
}

// KeyInfo describes a master encryption key.
type KeyInfo struct {
	ID                string
	CompartmentID     string
	VaultID           string
	DisplayName       string
	Shape             KeyShape
	ProtectionMode    string
	LifecycleState    string
	CurrentKeyVersion string
	TimeCreated       string
	TimeOfDeletion    string
	Etag              string
	FreeformTags      map[string]string
}

// KeyVersionInfo describes one version of a master encryption key. Rotating a
// key is creating a new version of it.
type KeyVersionInfo struct {
	ID             string
	KeyID          string
	VaultID        string
	CompartmentID  string
	LifecycleState string
	TimeCreated    string
	TimeOfDeletion string
	Etag           string
}

type keyData struct {
	ID             string
	VaultID        string
	DisplayName    string
	Shape          KeyShape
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
}

// CreateKey creates a master encryption key in a vault, along with its first
// key version.
func (m *Mock) CreateKey(spec *KeySpec) (*KeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if spec.DisplayName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "displayName is required")
	}

	if spec.VaultID == "" {
		id, err := m.soleVaultLocked()
		if err != nil {
			return nil, err
		}

		spec.VaultID = id
	}

	if err := m.requireActiveVaultLocked(spec.VaultID); err != nil {
		return nil, err
	}

	mode, err := protectionMode(spec.ProtectionMode)
	if err != nil {
		return nil, err
	}

	if err := validateShape(spec.Shape); err != nil {
		return nil, err
	}

	k := m.newKeyLocked(spec, mode)

	info := m.toKeyInfo(k)

	return &info, nil
}

// newKeyLocked stores a key built from spec and mints its first version.
func (m *Mock) newKeyLocked(spec *KeySpec, mode string) *keyData {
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

	m.keys.Set(id, k)
	k.CurrentVersion = m.newKeyVersionLocked(k).ID

	return k
}

// newKeyVersionLocked mints a key version and points the key at it.
func (m *Mock) newKeyVersionLocked(k *keyData) *keyVersionData {
	kv := &keyVersionData{
		ID:          m.newOCID(typeKeyVersion),
		KeyID:       k.ID,
		VaultID:     k.VaultID,
		TimeCreated: m.now(),
		Etag:        newEtag(),
		Scope:       k.Scope,
	}

	m.keyVersions.Set(kv.ID, kv)

	return kv
}

// GetKey returns a key by OCID.
func (m *Mock) GetKey(id string) (*KeyInfo, error) {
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
func (m *Mock) ListKeys(compartmentID, vaultID string) ([]KeyInfo, error) {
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
	out := make([]KeyInfo, 0, m.keys.Len())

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
func (m *Mock) UpdateKey(id string, upd Update) (*KeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyMatchLocked(id, upd.IfMatch)
	if err != nil {
		return nil, err
	}

	if m.keyStateLocked(k) == StateDisabled && !upd.changesKey(k) {
		info := m.toKeyInfo(k)

		return &info, nil
	}

	if _, err := m.requireEnabledKeyLocked(id); err != nil {
		return nil, err
	}

	if upd.DisplayName != nil {
		k.DisplayName = *upd.DisplayName
	}

	if upd.FreeformTags != nil {
		k.FreeformTags = copyTags(upd.FreeformTags)
	}

	k.Etag = newEtag()

	info := m.toKeyInfo(k)

	return &info, nil
}

// changesKey reports whether the update would alter the key.
func (upd *Update) changesKey(k *keyData) bool {
	return (upd.DisplayName != nil && *upd.DisplayName != k.DisplayName) ||
		(upd.FreeformTags != nil && !maps.Equal(upd.FreeformTags, k.FreeformTags))
}

// ScheduleKeyDeletion marks a key for deletion at the given time, which must
// fall between 7 and 30 days out.
func (m *Mock) ScheduleKeyDeletion(id, at, ifMatch string) (*KeyInfo, error) {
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

	m.markKeyPendingLocked(k, when, false)

	info := m.toKeyInfo(k)

	return &info, nil
}

// CancelKeyDeletion returns a key scheduled for deletion to the state it was
// in before, ENABLED or DISABLED.
func (m *Mock) CancelKeyDeletion(id, ifMatch string) (*KeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyMatchLocked(id, ifMatch)
	if err != nil {
		return nil, err
	}

	if k.LifecycleState != StatePendingDeletion {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "key %s is not scheduled for deletion", id)
	}

	restoreKey(k)

	info := m.toKeyInfo(k)

	return &info, nil
}

// ChangeKeyCompartment moves a key to another compartment and returns the
// key's new etag.
func (m *Mock) ChangeKeyCompartment(id, compartmentID, ifMatch string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.keyLocked(id)
	if err != nil {
		return "", err
	}

	return moveCompartment(&k.Scope, &k.Etag, compartmentID, ifMatch)
}

// CreateKeyVersion rotates a key: it mints a new version and makes it the
// key's current one. Earlier versions stay readable, as in real OCI.
func (m *Mock) CreateKeyVersion(keyID string) (*KeyVersionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, err := m.requireEnabledKeyLocked(keyID)
	if err != nil {
		return nil, err
	}

	kv := m.newKeyVersionLocked(k)
	k.CurrentVersion = kv.ID
	k.Etag = newEtag()

	info := toKeyVersionInfo(kv)

	return &info, nil
}

// GetKeyVersion returns one version of a key.
func (m *Mock) GetKeyVersion(keyID, versionID string) (*KeyVersionInfo, error) {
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
func (m *Mock) ListKeyVersions(keyID string) ([]KeyVersionInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, err := m.keyLocked(keyID); err != nil {
		return nil, err
	}

	out := make([]KeyVersionInfo, 0, m.keyVersions.Len())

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
func validateShape(shape KeyShape) error {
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

	if shape.Algorithm != AlgorithmECDSA && shape.CurveID != "" {
		return cerrors.Newf(cerrors.InvalidArgument, "keyShape.curveId does not apply to a %s key", shape.Algorithm)
	}

	return nil
}

func (m *Mock) toKeyInfo(k *keyData) KeyInfo {
	return KeyInfo{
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

func toKeyVersionInfo(kv *keyVersionData) KeyVersionInfo {
	state := StateEnabled
	if kv.TimeOfDeletion != "" {
		state = StatePendingDeletion
	}

	return KeyVersionInfo{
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
