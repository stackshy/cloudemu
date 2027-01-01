package vault

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

type secretData struct {
	ID             string
	VaultID        string
	KeyID          string
	Name           string
	Description    string
	LifecycleState string
	TimeCreated    string
	TimeUpdated    string
	TimeOfDeletion string
	Etag           string
	CurrentVersion int64
	NextVersion    int64
	Versions       []*versionData
	Scope          scope.Scope
	FreeformTags   map[string]string
}

// CreateOCISecret creates a secret and its first version in a vault.
//
//cloudemu:operation workrequest
func (m *Mock) CreateOCISecret(_ context.Context, spec *driver.OCISecretSpec) (*driver.OCISecretInfo, error) {
	if err := checkSupported(spec.Unsupported); err != nil {
		return nil, err
	}

	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	if spec.Content == nil {
		return nil, required("secretContent")
	}

	if err := checkContentType(spec.ContentType); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.validateSecretSpecLocked(spec); err != nil {
		return nil, err
	}

	s := m.newSecretLocked(spec)

	info := toSecretInfo(s)

	return &info, nil
}

// validateSecretSpecLocked checks a create against the vault, the key and the
// names already taken.
func (m *Mock) validateSecretSpecLocked(spec *driver.OCISecretSpec) error {
	if spec.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "secretName is required")
	}

	if err := validateSecretName(spec.Name); err != nil {
		return err
	}

	if spec.VaultID == "" {
		return cerrors.New(cerrors.InvalidArgument, "vaultId is required")
	}

	if spec.KeyID == "" {
		return cerrors.New(cerrors.InvalidArgument, "keyId is required")
	}

	if err := m.requireActiveVaultLocked(spec.VaultID); err != nil {
		return err
	}

	if err := m.enabledKeyLocked(spec.KeyID, spec.VaultID); err != nil {
		return err
	}

	if s, ok := m.secretByNameLocked(spec.VaultID, spec.Name); ok {
		if s.LifecycleState == StatePendingDeletion {
			return cerrors.Newf(cerrors.InvalidArgument,
				"secret name %q already exists in vault %s and is pending deletion", spec.Name, spec.VaultID)
		}

		return cerrors.Newf(cerrors.AlreadyExists, "secret %q already exists in vault %s", spec.Name, spec.VaultID)
	}

	return nil
}

// validateSecretName checks the characters OCI allows in a secret name.
func validateSecretName(name string) error {
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return cerrors.Newf(cerrors.InvalidArgument,
				"secret name %q may hold only ASCII letters, digits, '-', '_' and '.'", name)
		}
	}

	return nil
}

// newSecretLocked stores a secret built from spec, with its first version
// staged CURRENT.
func (m *Mock) newSecretLocked(spec *driver.OCISecretSpec) *secretData {
	id := m.newOCID(typeSecret)
	s := &secretData{
		ID:             id,
		VaultID:        spec.VaultID,
		KeyID:          spec.KeyID,
		Name:           spec.Name,
		Description:    spec.Description,
		LifecycleState: StateActive,
		TimeCreated:    m.now(),
		TimeUpdated:    m.now(),
		NextVersion:    1,
		Scope:          scope.Scope{Compartment: m.compartmentOr(spec.CompartmentID)},
		FreeformTags:   copyTags(spec.FreeformTags),
	}

	m.addVersionLocked(s, spec.Content, spec.ContentName, StageCurrent)
	m.secrets.Set(id, s)

	return s
}

// GetOCISecret returns a secret by OCID.
func (m *Mock) GetOCISecret(_ context.Context, id string) (*driver.OCISecretInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, err := m.secretLocked(id)
	if err != nil {
		return nil, err
	}

	info := toSecretInfo(s)

	return &info, nil
}

// ListOCISecrets returns the secrets in a compartment, further filtered to one
// vault and one name when those are non-empty, ordered by OCID.
func (m *Mock) ListOCISecrets(_ context.Context, compartmentID, vaultID, name string) ([]driver.OCISecretInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	filter := scope.Scope{Compartment: compartmentID}
	out := make([]driver.OCISecretInfo, 0, m.secrets.Len())

	for _, s := range m.secrets.SortedValues() {
		if !s.Scope.Matches(filter) {
			continue
		}

		if (vaultID != "" && s.VaultID != vaultID) || (name != "" && s.Name != name) {
			continue
		}

		out = append(out, toSecretInfo(s))
	}

	return out, nil
}

// UpdateOCISecret applies a secret update: a new description or tag set, a
// re-key, a new version, or the promotion of an existing version to CURRENT.
//
//cloudemu:operation workrequest
func (m *Mock) UpdateOCISecret(_ context.Context, id string, upd *driver.OCISecretUpdate) (*driver.OCISecretInfo, error) {
	if err := checkSupported(upd.Unsupported); err != nil {
		return nil, err
	}

	if upd.KeyID != "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "keyId cannot be changed on update")
	}

	if err := checkContentType(upd.ContentType); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.secretMatchLocked(id, upd.IfMatch)
	if err != nil {
		return nil, err
	}

	if s.LifecycleState != StateActive {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "secret %s is %s", id, s.LifecycleState)
	}

	return m.changeSecretLocked(id, func(s *secretData) error {
		if err := m.applySecretVersionUpdateLocked(s, upd); err != nil {
			return err
		}

		if upd.Description != nil {
			s.Description = *upd.Description
		}

		if upd.FreeformTags != nil {
			s.FreeformTags = copyTags(upd.FreeformTags)
		}

		s.TimeUpdated = m.now()

		return nil
	})
}

// changeSecretLocked edits the secret stored under id, gives it a new etag and
// returns it. A failed fn changes nothing. Callers hold mu and have found the
// secret.
func (m *Mock) changeSecretLocked(id string, fn func(*secretData) error) (*driver.OCISecretInfo, error) {
	var info driver.OCISecretInfo

	_, err := m.secrets.Mutate(id, func(p **secretData) error {
		if err := fn(*p); err != nil {
			return err
		}

		(*p).Etag = newEtag()
		info = toSecretInfo(*p)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &info, nil
}

// applySecretVersionUpdateLocked adds the version an update carries and
// promotes the one it names. New content is encrypted under the secret's key, so
// that key must be ENABLED, as it must be to create the secret.
func (m *Mock) applySecretVersionUpdateLocked(s *secretData, upd *driver.OCISecretUpdate) error {
	if upd.ContentGiven {
		stage, err := newVersionStage(upd.Stage)
		if err != nil {
			return err
		}

		if versionNameTaken(s, upd.ContentName) {
			return cerrors.Newf(cerrors.AlreadyExists,
				"secret %s already has a version named %q", s.ID, upd.ContentName)
		}

		if _, err := m.requireEnabledKeyLocked(s.KeyID); err != nil {
			return err
		}

		m.addVersionLocked(s, upd.Content, upd.ContentName, stage)
	}

	if upd.CurrentVersionNumber != nil {
		return promoteVersion(s, *upd.CurrentVersionNumber)
	}

	return nil
}

// ScheduleOCISecretDeletion marks a secret for deletion at the given time,
// which must fall between 1 and 30 days out. An empty time takes the far end,
// as real OCI does. Nothing reaps the secret: it stays PENDING_DELETION, and
// keeps its OCID and versions, until the deletion is canceled.
//
//cloudemu:operation workrequest
func (m *Mock) ScheduleOCISecretDeletion(_ context.Context, id, at, ifMatch string) (*driver.OCISecretInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.secretMatchLocked(id, ifMatch); err != nil {
		return nil, err
	}

	when, err := m.deletionTime(at, minSecretDeletionDays)
	if err != nil {
		return nil, err
	}

	return m.scheduleSecretLocked(id, when)
}

// scheduleSecretLocked moves a secret into PENDING_DELETION.
func (m *Mock) scheduleSecretLocked(id, when string) (*driver.OCISecretInfo, error) {
	return m.changeSecretLocked(id, func(s *secretData) error {
		if s.LifecycleState == StatePendingDeletion {
			return cerrors.Newf(cerrors.FailedPrecondition, "secret %s is already scheduled for deletion", id)
		}

		s.LifecycleState = StatePendingDeletion
		s.TimeOfDeletion = when

		return nil
	})
}

// CancelOCISecretDeletion returns a secret scheduled for deletion to ACTIVE.
//
//cloudemu:operation workrequest
func (m *Mock) CancelOCISecretDeletion(_ context.Context, id, ifMatch string) (*driver.OCISecretInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.secretMatchLocked(id, ifMatch); err != nil {
		return nil, err
	}

	return m.changeSecretLocked(id, func(s *secretData) error {
		if s.LifecycleState != StatePendingDeletion {
			return cerrors.Newf(cerrors.FailedPrecondition, "secret %s is not scheduled for deletion", id)
		}

		s.LifecycleState = StateActive
		s.TimeOfDeletion = ""

		return nil
	})
}

// ChangeSecretCompartment moves a secret to another compartment and returns
// the secret's new etag.
//
//cloudemu:operation workrequest
func (m *Mock) ChangeSecretCompartment(_ context.Context, id, compartmentID, ifMatch string) (string, error) {
	if err := ocierr.RequireCompartment(compartmentID); err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.secretLocked(id)
	if err != nil {
		return "", err
	}

	if moveErr := checkEtag(s.Etag, ifMatch); moveErr != nil {
		return "", moveErr
	}

	info, err := m.changeSecretLocked(id, func(s *secretData) error {
		s.Scope = scope.Scope{Compartment: compartmentID}

		return nil
	})
	if err != nil {
		return "", err
	}

	return info.Etag, nil
}

// secretCompartment returns the compartment a secret lives in.
func (m *Mock) secretCompartment(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.secrets.Get(id)
	if !ok {
		return ""
	}

	return s.Scope.Compartment
}

// secretLocked reads a secret, reporting OCI's not-found for an unknown OCID.
func (m *Mock) secretLocked(id string) (*secretData, error) {
	s, ok := m.secrets.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "secret %s not found", id)
	}

	return s, nil
}

// secretByNameLocked finds a secret by name within one vault. OCI scopes
// secret names to the vault, so the same name in another vault is a different
// secret. A secret pending deletion keeps its name, as in real OCI.
func (m *Mock) secretByNameLocked(vaultID, name string) (*secretData, bool) {
	for _, s := range m.secrets.SortedValues() {
		if s.VaultID == vaultID && s.Name == name {
			return s, true
		}
	}

	return nil, false
}

// liveSecretByNameLocked finds the first live secret of that name in any vault.
// The portable create uses it to refuse a name it could not then read back.
func (m *Mock) liveSecretByNameLocked(name string) (*secretData, bool) {
	for _, s := range m.secrets.SortedValues() {
		if s.Name == name && s.LifecycleState == StateActive {
			return s, true
		}
	}

	return nil, false
}

// secretByVaultAndNameLocked resolves OCI's getByName addressing.
func (m *Mock) secretByVaultAndNameLocked(vaultID, name string) (*secretData, error) {
	if vaultID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "vaultId is required")
	}

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "secretName is required")
	}

	if s, ok := m.secretByNameLocked(vaultID, name); ok {
		return s, nil
	}

	return nil, cerrors.Newf(cerrors.NotFound, "secret %q not found in vault %s", name, vaultID)
}

func toSecretInfo(s *secretData) driver.OCISecretInfo {
	return driver.OCISecretInfo{
		ID:                   s.ID,
		CompartmentID:        s.Scope.Compartment,
		VaultID:              s.VaultID,
		KeyID:                s.KeyID,
		Name:                 s.Name,
		Description:          s.Description,
		LifecycleState:       s.LifecycleState,
		CurrentVersionNumber: s.CurrentVersion,
		TimeCreated:          s.TimeCreated,
		TimeOfDeletion:       s.TimeOfDeletion,
		Etag:                 s.Etag,
		FreeformTags:         copyTags(s.FreeformTags),
	}
}
