package vault

import (
	"context"
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Entity types of a vault work request.
const (
	entityVault         = "vault"
	entityKey           = "key"
	entityKeyVersion    = "keyversion"
	entitySecret        = "secret"
	entitySecretVersion = "secretversion"
)

// The describe functions of the methods marked //cloudemu:operation.

func (m *Mock) createVaultOperation(_ context.Context, _ *VaultSpec, out *VaultInfo) (opdriver.Start, bool) {
	return m.work("CREATE_VAULT", ociwork.Created, entityVault, out.CompartmentID, out.ID), true
}

func (m *Mock) updateVaultOperation(_ context.Context, _ string, _ Update, out *VaultInfo) (opdriver.Start, bool) {
	return m.work("UPDATE_VAULT", ociwork.Updated, entityVault, out.CompartmentID, out.ID), true
}

func (m *Mock) scheduleVaultDeletionOperation(_ context.Context, _, _, _ string, out *VaultInfo) (opdriver.Start, bool) {
	return m.work("SCHEDULE_VAULT_DELETION", ociwork.Updated, entityVault, out.CompartmentID, out.ID), true
}

func (m *Mock) cancelVaultDeletionOperation(_ context.Context, _, _ string, out *VaultInfo) (opdriver.Start, bool) {
	return m.work("CANCEL_VAULT_DELETION", ociwork.Updated, entityVault, out.CompartmentID, out.ID), true
}

func (m *Mock) changeVaultCompartmentOperation(_ context.Context, id, compartmentID, _, _ string) (opdriver.Start, bool) {
	return m.work("CHANGE_VAULT_COMPARTMENT", ociwork.Updated, entityVault, compartmentID, id), true
}

func (m *Mock) createKeyOperation(_ context.Context, _ *KeySpec, out *KeyInfo) (opdriver.Start, bool) {
	return m.work("CREATE_KEY", ociwork.Created, entityKey, out.CompartmentID, out.ID), true
}

func (m *Mock) updateKeyOperation(_ context.Context, _ string, _ Update, out *KeyInfo) (opdriver.Start, bool) {
	return m.keyUpdate("UPDATE_KEY", out)
}

func (m *Mock) enableKeyOperation(_ context.Context, _, _ string, out *KeyInfo) (opdriver.Start, bool) {
	return m.keyUpdate("ENABLE_KEY", out)
}

func (m *Mock) disableKeyOperation(_ context.Context, _, _ string, out *KeyInfo) (opdriver.Start, bool) {
	return m.keyUpdate("DISABLE_KEY", out)
}

func (m *Mock) scheduleKeyDeletionOperation(_ context.Context, _, _, _ string, out *KeyInfo) (opdriver.Start, bool) {
	return m.keyUpdate("SCHEDULE_KEY_DELETION", out)
}

func (m *Mock) cancelKeyDeletionOperation(_ context.Context, _, _ string, out *KeyInfo) (opdriver.Start, bool) {
	return m.keyUpdate("CANCEL_KEY_DELETION", out)
}

func (m *Mock) changeKeyCompartmentOperation(_ context.Context, id, compartmentID, _, _ string) (opdriver.Start, bool) {
	return m.work("CHANGE_KEY_COMPARTMENT", ociwork.Updated, entityKey, compartmentID, id), true
}

func (m *Mock) createKeyVersionOperation(_ context.Context, _ string, out *KeyVersionInfo) (opdriver.Start, bool) {
	return m.work("CREATE_KEY_VERSION", ociwork.Created, entityKeyVersion, out.CompartmentID, out.ID), true
}

func (m *Mock) scheduleKeyVersionDeletionOperation(
	_ context.Context, _, _, _, _ string, out *KeyVersionInfo,
) (opdriver.Start, bool) {
	return m.work("SCHEDULE_KEY_VERSION_DELETION", ociwork.Updated, entityKeyVersion, out.CompartmentID, out.ID), true
}

func (m *Mock) cancelKeyVersionDeletionOperation(
	_ context.Context, _, _, _ string, out *KeyVersionInfo,
) (opdriver.Start, bool) {
	return m.work("CANCEL_KEY_VERSION_DELETION", ociwork.Updated, entityKeyVersion, out.CompartmentID, out.ID), true
}

func (m *Mock) createOCISecretOperation(_ context.Context, _ *SecretSpec, out *SecretInfo) (opdriver.Start, bool) {
	return m.work("CREATE_SECRET", ociwork.Created, entitySecret, out.CompartmentID, out.ID), true
}

func (m *Mock) updateOCISecretOperation(_ context.Context, _ string, _ *SecretUpdate, out *SecretInfo) (opdriver.Start, bool) {
	return m.work("UPDATE_SECRET", ociwork.Updated, entitySecret, out.CompartmentID, out.ID), true
}

func (m *Mock) scheduleOCISecretDeletionOperation(_ context.Context, _, _, _ string, out *SecretInfo) (opdriver.Start, bool) {
	return m.work("SCHEDULE_SECRET_DELETION", ociwork.Updated, entitySecret, out.CompartmentID, out.ID), true
}

func (m *Mock) cancelOCISecretDeletionOperation(_ context.Context, _, _ string, out *SecretInfo) (opdriver.Start, bool) {
	return m.work("CANCEL_SECRET_DELETION", ociwork.Updated, entitySecret, out.CompartmentID, out.ID), true
}

func (m *Mock) changeSecretCompartmentOperation(_ context.Context, id, compartmentID, _, _ string) (opdriver.Start, bool) {
	return m.work("CHANGE_SECRET_COMPARTMENT", ociwork.Updated, entitySecret, compartmentID, id), true
}

func (m *Mock) scheduleSecretVersionDeletionOperation(
	_ context.Context, secretID string, number int64, _, _ string, _ *SecretVersionInfo,
) (opdriver.Start, bool) {
	return m.secretVersionWork("SCHEDULE_SECRET_VERSION_DELETION", secretID, number), true
}

func (m *Mock) cancelSecretVersionDeletionOperation(
	_ context.Context, secretID string, number int64, _ string, _ *SecretVersionInfo,
) (opdriver.Start, bool) {
	return m.secretVersionWork("CANCEL_SECRET_VERSION_DELETION", secretID, number), true
}

func (m *Mock) keyUpdate(operation string, k *KeyInfo) (opdriver.Start, bool) {
	return m.work(operation, ociwork.Updated, entityKey, k.CompartmentID, k.ID), true
}

// secretVersionWork names the version by its secret and number: OCI gives a
// version no OCID of its own.
func (m *Mock) secretVersionWork(operation, secretID string, number int64) opdriver.Start {
	return m.work(operation, ociwork.Updated, entitySecretVersion, m.secretCompartment(secretID),
		secretID+"/versions/"+strconv.FormatInt(number, 10))
}

func (m *Mock) work(operation, action, entity, compartmentID, id string) opdriver.Start {
	return ociwork.Request(m.opts, "vault", compartmentID, operation,
		opdriver.Resource{Type: entity, ID: id, Action: action})
}
