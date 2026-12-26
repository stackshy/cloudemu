package vault

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// TestVaultOperations: every call names its vault, key or secret with the
// action OCI reports, and a scheduled deletion is an update.
func TestVaultOperations(t *testing.T) {
	const compartment = "ocid1.compartment.oc1..a"

	m := New(config.NewOptions())
	ctx := t.Context()
	v := &driver.OCIVaultInfo{ID: "ocid1.vault.oc1.iad.v", CompartmentID: compartment}
	k := &driver.OCIKeyInfo{ID: "ocid1.key.oc1.iad.k", CompartmentID: compartment}
	kv := &driver.OCIKeyVersionInfo{ID: "ocid1.keyversion.oc1.iad.kv", CompartmentID: compartment}
	s := &driver.OCISecretInfo{ID: "ocid1.vaultsecret.oc1.iad.s", CompartmentID: compartment}

	type describe = func() (opdriver.Start, bool)

	for _, tc := range []struct {
		typ, entity, id, action string
		describe                describe
	}{
		{"CREATE_VAULT", "vault", v.ID, ociwork.Created, func() (opdriver.Start, bool) { return m.createVaultOperation(ctx, nil, v) }},
		{"UPDATE_VAULT", "vault", v.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.updateVaultOperation(ctx, v.ID, driver.OCIVaultUpdate{}, v)
		}},
		{"SCHEDULE_VAULT_DELETION", "vault", v.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.scheduleVaultDeletionOperation(ctx, v.ID, "", "", v)
		}},
		{"CANCEL_VAULT_DELETION", "vault", v.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.cancelVaultDeletionOperation(ctx, v.ID, "", v)
		}},
		{"CHANGE_VAULT_COMPARTMENT", "vault", v.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.changeVaultCompartmentOperation(ctx, v.ID, compartment, "", "")
		}},
		{"CREATE_KEY", "key", k.ID, ociwork.Created, func() (opdriver.Start, bool) { return m.createKeyOperation(ctx, nil, k) }},
		{"UPDATE_KEY", "key", k.ID, ociwork.Updated, func() (opdriver.Start, bool) { return m.updateKeyOperation(ctx, k.ID, driver.OCIVaultUpdate{}, k) }},
		{"ENABLE_KEY", "key", k.ID, ociwork.Updated, func() (opdriver.Start, bool) { return m.enableKeyOperation(ctx, k.ID, "", k) }},
		{"DISABLE_KEY", "key", k.ID, ociwork.Updated, func() (opdriver.Start, bool) { return m.disableKeyOperation(ctx, k.ID, "", k) }},
		{"SCHEDULE_KEY_DELETION", "key", k.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.scheduleKeyDeletionOperation(ctx, k.ID, "", "", k)
		}},
		{"CANCEL_KEY_DELETION", "key", k.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.cancelKeyDeletionOperation(ctx, k.ID, "", k)
		}},
		{"CHANGE_KEY_COMPARTMENT", "key", k.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.changeKeyCompartmentOperation(ctx, k.ID, compartment, "", "")
		}},
		{"CREATE_KEY_VERSION", "keyversion", kv.ID, ociwork.Created, func() (opdriver.Start, bool) {
			return m.createKeyVersionOperation(ctx, k.ID, kv)
		}},
		{"SCHEDULE_KEY_VERSION_DELETION", "keyversion", kv.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.scheduleKeyVersionDeletionOperation(ctx, k.ID, kv.ID, "", "", kv)
		}},
		{"CANCEL_KEY_VERSION_DELETION", "keyversion", kv.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.cancelKeyVersionDeletionOperation(ctx, k.ID, kv.ID, "", kv)
		}},
		{"CREATE_SECRET", "secret", s.ID, ociwork.Created, func() (opdriver.Start, bool) {
			return m.createOCISecretOperation(ctx, nil, s)
		}},
		{"UPDATE_SECRET", "secret", s.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.updateOCISecretOperation(ctx, s.ID, nil, s)
		}},
		{"SCHEDULE_SECRET_DELETION", "secret", s.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.scheduleOCISecretDeletionOperation(ctx, s.ID, "", "", s)
		}},
		{"CANCEL_SECRET_DELETION", "secret", s.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.cancelOCISecretDeletionOperation(ctx, s.ID, "", s)
		}},
		{"CHANGE_SECRET_COMPARTMENT", "secret", s.ID, ociwork.Updated, func() (opdriver.Start, bool) {
			return m.changeSecretCompartmentOperation(ctx, s.ID, compartment, "", "")
		}},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			got, ok := tc.describe()
			assert.True(t, ok)
			assert.Equal(t, tc.typ, got.Type)
			assert.Equal(t, compartment, got.Parent)
			assert.Equal(t, []opdriver.Resource{{Type: tc.entity, ID: tc.id, Action: tc.action}}, got.Resources)
		})
	}

	version, ok := m.scheduleSecretVersionDeletionOperation(ctx, s.ID, 2, "", "", nil)
	assert.True(t, ok)
	assert.Equal(t, s.ID+"/versions/2", version.Target, "OCI gives a secret version no OCID")
}
