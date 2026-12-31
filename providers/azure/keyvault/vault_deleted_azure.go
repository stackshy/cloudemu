package keyvault

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// deletedVault is a soft-deleted vault: its ARM record, the captured data-plane
// contents (nil when it had none) and the dates Azure reports. Fields are
// exported so the record serializes with the provider snapshot.
type deletedVault struct {
	Info               *driver.KVVaultInfo `json:"info"`
	DeletionDate       time.Time           `json:"deletionDate"`
	ScheduledPurgeDate time.Time           `json:"scheduledPurgeDate"`
	Contents           *vaultSnapshot      `json:"contents,omitempty"`
}

func cloneDeletedVault(in *deletedVault) *deletedVault {
	out := *in
	out.Info = cloneVaultInfo(in.Info)

	return &out
}

// normalizeLocation folds "East US" and "eastus" to one form.
func normalizeLocation(l string) string {
	return strings.ToLower(strings.ReplaceAll(l, " ", ""))
}

// expireDeletedVaults drops soft-deleted vaults whose retention has elapsed,
// which is what Azure does at the scheduled purge date, purge protection or not.
func (m *Mock) expireDeletedVaults() {
	now := m.opts.Clock.Now()

	for name, dv := range m.deletedVaults.All() {
		if !now.Before(dv.ScheduledPurgeDate) {
			m.discardDeleted(name)
		}
	}
}

// takeDeletedForCreate applies the soft-delete rules to a create. A name that
// is soft-deleted conflicts unless createMode is recover, which consumes the
// deleted vault and returns its contents to restore. A recover with nothing
// deleted under that name is NotFound.
func (m *Mock) takeDeletedForCreate(cfg *driver.KVVaultConfig) (*vaultSnapshot, error) {
	dv, deleted := m.deletedVaults.Get(cfg.Name)
	recoverMode := cfg.Properties.CreateMode == driver.KVCreateModeRecover

	switch {
	case deleted && !recoverMode:
		return nil, errors.Newf(errors.AlreadyExists,
			"A vault with the same name %q already exists in deleted state. "+
				"You need to either recover or purge existing key vault.", cfg.Name)
	case !deleted && recoverMode:
		return nil, errors.Newf(errors.NotFound, "A deleted vault %q was not found to recover.", cfg.Name)
	case !deleted:
		return nil, nil //nolint:nilnil // a plain create has nothing to recover
	}

	if !strings.EqualFold(dv.Info.Scope.Subscription, cfg.Scope.Subscription) {
		return nil, errors.Newf(errors.NotFound, "A deleted vault %q was not found to recover.", cfg.Name)
	}

	if err := keepPurgeProtection(&dv.Info.Properties, &cfg.Properties); err != nil {
		return nil, err
	}

	m.deletedVaults.Delete(cfg.Name)

	return dv.Contents, nil
}

// discardDeleted removes a deleted vault for good and clears the name's live
// data-plane store, so nothing written to it after the delete survives into a
// later vault of the same name.
func (m *Mock) discardDeleted(name string) {
	m.deletedVaults.Delete(name)

	if name != defaultVault {
		m.vaults.Delete(name)
	}
}

// IsVaultSoftDeleted reports whether name is a soft-deleted vault, whose
// data plane no longer exists.
//
//cloudemu:nointercept a state lookup for the disk encryption set handler; no Azure operation
func (m *Mock) IsVaultSoftDeleted(name string) bool {
	m.expireDeletedVaults()

	return m.deletedVaults.Has(name)
}

func (m *Mock) findDeleted(subscription, location, name string) (*deletedVault, error) {
	m.expireDeletedVaults()

	dv, ok := m.deletedVaults.Get(name)
	if !ok || !strings.EqualFold(dv.Info.Scope.Subscription, subscription) ||
		normalizeLocation(dv.Info.Location) != normalizeLocation(location) {
		return nil, errors.Newf(errors.NotFound, "The deleted vault %q was not found.", name)
	}

	return dv, nil
}

func toDriverDeleted(dv *deletedVault) driver.KVDeletedVault {
	return driver.KVDeletedVault{
		Vault:              *cloneVaultInfo(dv.Info),
		DeletionDate:       dv.DeletionDate,
		ScheduledPurgeDate: dv.ScheduledPurgeDate,
	}
}

// GetDeletedVault returns a soft-deleted vault.
func (m *Mock) GetDeletedVault(_ context.Context, subscription, location, name string) (*driver.KVDeletedVault, error) {
	dv, err := m.findDeleted(subscription, location, name)
	if err != nil {
		return nil, err
	}

	out := toDriverDeleted(dv)

	return &out, nil
}

// ListDeletedVaults returns the subscription's soft-deleted vaults by name.
func (m *Mock) ListDeletedVaults(_ context.Context, subscription string) ([]driver.KVDeletedVault, error) {
	m.expireDeletedVaults()

	out := []driver.KVDeletedVault{}

	for _, dv := range m.deletedVaults.All() {
		if strings.EqualFold(dv.Info.Scope.Subscription, subscription) {
			out = append(out, toDriverDeleted(dv))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Vault.Name < out[j].Vault.Name })

	return out, nil
}

// PurgeDeletedVault permanently removes a soft-deleted vault. A vault with purge
// protection cannot be purged before its scheduled purge date.
//
//cloudemu:operation arm
func (m *Mock) PurgeDeletedVault(_ context.Context, subscription, location, name string) error {
	dv, err := m.findDeleted(subscription, location, name)
	if err != nil {
		return err
	}

	if p := dv.Info.Properties.EnablePurgeProtection; p != nil && *p {
		return errors.Newf(errors.FailedPrecondition,
			"Vault %q has purge protection enabled and cannot be purged until %s.",
			name, dv.ScheduledPurgeDate.Format(time.RFC3339))
	}

	m.discardDeleted(name)

	return nil
}

const (
	nameReasonInvalid       = "AccountNameInvalid"
	nameReasonAlreadyExists = "AlreadyExists"
)

// CheckVaultNameAvailability reports whether name can be used for a new vault.
// A malformed name is AccountNameInvalid; a live vault, or a soft-deleted one
// that still holds the name, is AlreadyExists.
func (m *Mock) CheckVaultNameAvailability(_ context.Context, name string) driver.KVNameAvailability {
	if !validVaultName(name) {
		return driver.KVNameAvailability{
			Reason: nameReasonInvalid,
			Message: "Vault name must be between 3-24 alphanumeric characters. The name must begin with a letter, " +
				"end with a letter or digit, and not contain consecutive hyphens.",
		}
	}

	m.expireDeletedVaults()

	if m.armVaults.Has(name) || m.deletedVaults.Has(name) {
		return driver.KVNameAvailability{
			Reason: nameReasonAlreadyExists,
			Message: "The vault name '" + name + "' is already in use. Vault names are globally unique so it is " +
				"possible that the name is already taken. If you are sure that the vault name was not taken then " +
				"it is possible that a vault with the same name was recently deleted but not purged after being " +
				"placed in a recoverable state. If the vault is in a recoverable state then the vault will need to " +
				"be purged before reusing the name. For more information on soft delete and purge protection see " +
				"https://docs.microsoft.com/azure/key-vault/general/soft-delete-overview",
		}
	}

	return driver.KVNameAvailability{Available: true}
}

// CheckManagedHSMNameAvailability reports a Managed HSM name as available when
// it is well formed; no Managed HSM exists to conflict with.
func (*Mock) CheckManagedHSMNameAvailability(_ context.Context, name string) driver.KVNameAvailability {
	if !validVaultName(name) {
		return driver.KVNameAvailability{
			Reason: nameReasonInvalid,
			Message: "Managed HSM name must be between 3-24 alphanumeric characters. The name must begin with a letter, " +
				"end with a letter or digit, and not contain consecutive hyphens.",
		}
	}

	return driver.KVNameAvailability{Available: true}
}
