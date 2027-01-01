package keyvault

import (
	"cmp"
	"context"
	"sort"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// CreateOrUpdateVault creates a vault or replaces an existing one's
// properties/tags (ARM PUT semantics). Vault names are globally unique, so the
// store is keyed by name; the request's scope (subscription/resource group) is
// recorded on the stored record for scoped lists and the Get scope check.
func (m *Mock) CreateOrUpdateVault(_ context.Context, cfg driver.KVVaultConfig) (*driver.KVVaultInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "vault name is required")
	}

	if err := m.checkVaultPut(&cfg); err != nil {
		return nil, err
	}

	if cfg.Properties.TenantID == "" {
		return nil, errors.New(errors.InvalidArgument, "the property 'tenantId' is required in the vault properties")
	}

	m.expireDeletedVaults()

	recovered, err := m.takeDeletedForCreate(&cfg)
	if err != nil {
		return nil, err
	}

	info := &driver.KVVaultInfo{
		Name:       cfg.Name,
		Location:   cmp.Or(cfg.Location, defaultLocation),
		Scope:      cfg.Scope,
		Tags:       copyTags(cfg.Tags),
		Properties: copyVaultProperties(cfg.Properties),
	}

	if info.Properties.VaultURI == "" {
		info.Properties.VaultURI = "https://" + cfg.Name + ".vault.azure.net/"
	}

	applyVaultPropertyDefaults(&info.Properties)
	info.Properties.CreateMode = ""

	if err := m.putVault(info); err != nil {
		return nil, err
	}

	if recovered != nil && cfg.Name != defaultVault {
		m.vaults.Delete(cfg.Name)

		if err := restoreVaultData(m.vault(cfg.Name), recovered); err != nil {
			return nil, err
		}
	}

	return cloneVaultInfo(info), nil
}

// putVault stores info as a full replace. The purge protection of a stored
// vault is compared in the same step as the write.
func (m *Mock) putVault(info *driver.KVVaultInfo) error {
	var err error

	found := m.armVaults.Update(info.Name, func(stored *driver.KVVaultInfo) *driver.KVVaultInfo {
		if err = keepPurgeProtection(&stored.Properties, &info.Properties); err != nil {
			return stored
		}

		return info
	})
	if !found {
		m.armVaults.Set(info.Name, info)
	}

	return err
}

// keepPurgeProtection carries the purge protection of a stored vault over to
// its new properties. Once on it stays on: Azure refuses false, and properties
// that leave it out do not turn it off.
// https://learn.microsoft.com/en-us/rest/api/keyvault/keyvault/vaults/update
func keepPurgeProtection(stored, next *driver.KVVaultProperties) error {
	if stored.EnablePurgeProtection == nil || !*stored.EnablePurgeProtection {
		return nil
	}

	if next.EnablePurgeProtection != nil && !*next.EnablePurgeProtection {
		return errors.NewReason(errors.InvalidArgument, "BadRequest",
			`The property "enablePurgeProtection" cannot be set to false. `+
				"Enabling the purge protection for a vault is an irreversible action.")
	}

	next.EnablePurgeProtection = copyBool(stored.EnablePurgeProtection)

	return nil
}

// defaultLocation is the region of a vault whose create named none.
const defaultLocation = "eastus"

// fillRestored gives a vault of an older state the defaults it was saved
// without.
func fillRestored(info *driver.KVVaultInfo) *driver.KVVaultInfo {
	out := cloneVaultInfo(info)
	out.Location = cmp.Or(out.Location, defaultLocation)
	out.Properties.SKU.Family = cmp.Or(out.Properties.SKU.Family, "A")
	out.Properties.SKU.Name = cmp.Or(out.Properties.SKU.Name, "standard")

	return out
}

// defaultSoftDeleteRetentionDays is the ARM default for softDeleteRetentionInDays
// when a create body omits it (Microsoft.KeyVault docs: default 90).
const defaultSoftDeleteRetentionDays = 90

// applyVaultPropertyDefaults materializes the server-side defaults that real
// Azure Key Vault stamps onto a vault whose create body omits them, so a
// round-trip GET (and Terraform's azurerm_key_vault refresh) sees them rather
// than drifting on the absent fields. Per the Microsoft.KeyVault/vaults REST
// contract (VaultProperties): softDeleteRetentionInDays defaults to 90, and
// enableRbacAuthorization / enabledForDeployment / enabledForDiskEncryption /
// enabledForTemplateDeployment each default to false when null/unspecified.
//
// enableSoftDelete is special: Microsoft mandates soft-delete on every new
// vault and, once on, it can never be turned off ("When creating a new key
// vault, soft-delete is on by default. Once soft-delete is enabled on a key
// vault, it can't be disabled." Key Vault soft-delete overview; VaultProperties:
// "Once set to true, it cannot be reverted to false."). So it is forced true
// unconditionally here: an explicit false on create is overridden, and a
// PATCH/PUT can never revert a true vault to false (both paths funnel through
// CreateOrUpdateVault → this helper).
func applyVaultPropertyDefaults(p *driver.KVVaultProperties) {
	enabled := true
	p.EnableSoftDelete = &enabled
	p.SKU.Family = cmp.Or(p.SKU.Family, "A")
	p.SKU.Name = cmp.Or(p.SKU.Name, "standard")

	if p.SoftDeleteRetentionInDays == 0 {
		p.SoftDeleteRetentionInDays = defaultSoftDeleteRetentionDays
	}

	defaultBoolFalse(&p.EnableRbacAuthorization)
	defaultBoolFalse(&p.EnabledForDeployment)
	defaultBoolFalse(&p.EnabledForDiskEncryption)
	defaultBoolFalse(&p.EnabledForTemplateDeployment)
}

// defaultBoolFalse stamps a false default onto an omitted (nil) *bool property,
// leaving an explicit true or false as the caller set it.
func defaultBoolFalse(pp **bool) {
	if *pp == nil {
		v := false
		*pp = &v
	}
}

// GetVault returns the vault by name. Scope enforcement is left to the caller
// (the ARM handler checks the URL's resource group against the record).
func (m *Mock) GetVault(_ context.Context, name string) (*driver.KVVaultInfo, error) {
	info, ok := m.armVaults.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "vault %q not found", name)
	}

	return cloneVaultInfo(info), nil
}

// ListVaults returns the vaults visible under filter (a zero filter lists all).
func (m *Mock) ListVaults(_ context.Context, filter scope.Scope) ([]driver.KVVaultInfo, error) {
	all := m.armVaults.All()

	out := make([]driver.KVVaultInfo, 0, len(all))

	for _, info := range all {
		if !info.Scope.Matches(filter) {
			continue
		}

		out = append(out, *cloneVaultInfo(info))
	}

	// Vaults are stored in a map, whose iteration order is randomized. Real ARM
	// list responses (Vaults.ListByResourceGroup / ListBySubscription, and the
	// azurerm_key_vaults data source that walks them) return a stable order, so
	// sort by the globally unique vault name to keep GETs deterministic and free
	// of Terraform plan churn.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// DeleteVault soft-deletes a vault: the ARM record and its secrets, keys and
// certificates move to the deleted-vault set (see vault_deleted_azure.go), where
// they stay until the vault is recovered or purged. The name stays reserved
// meanwhile.
func (m *Mock) DeleteVault(ctx context.Context, name string) (err error) {
	at := m.vaultScope(name)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.KeyVault/vaults", name)

	return m.softDelete(name)
}

func (m *Mock) softDelete(name string) error {
	info, ok := m.armVaults.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "vault %q not found", name)
	}

	var contents *vaultSnapshot

	if name != defaultVault {
		if vd, found := m.vaults.Get(name); found {
			vs, err := snapshotVaultData(vd)
			if err != nil {
				return err
			}

			contents = vs
		}
	}

	now := m.opts.Clock.Now().UTC()
	retention := info.Properties.SoftDeleteRetentionInDays

	if retention == 0 {
		retention = defaultSoftDeleteRetentionDays
	}

	m.deletedVaults.Set(name, &deletedVault{
		Info:               cloneVaultInfo(info),
		DeletionDate:       now,
		ScheduledPurgeDate: now.AddDate(0, 0, retention),
		Contents:           contents,
	})

	m.dropVault(name)

	return nil
}

// Purge soft-deletes every vault recorded under the resource group, with
// its access policies and data-plane contents. It backs the ARM resource-group
// delete cascade. An unscoped vault is never selected.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	for name, info := range m.armVaults.All() {
		if info.Scope.InResourceGroup(in.Subscription, in.ResourceGroup) {
			if err := m.softDelete(name); err != nil {
				return err
			}
		}
	}

	return nil
}

// dropVault removes a vault's ARM record and its data-plane store. The default
// vault's store backs the portable Secrets API and is never dropped.
func (m *Mock) dropVault(name string) bool {
	if !m.armVaults.Delete(name) {
		return false
	}

	if name != defaultVault {
		m.vaults.Delete(name)
	}

	return true
}

// cloneVaultInfo deep-copies a stored vault record so callers never alias the
// store's maps/slices.
func cloneVaultInfo(in *driver.KVVaultInfo) *driver.KVVaultInfo {
	out := *in
	out.Tags = copyTags(in.Tags)
	out.Properties = copyVaultProperties(in.Properties)

	return &out
}

// copyVaultProperties deep-copies the mutable slices/pointers of a vault's
// properties so a stored record and a returned copy share no backing storage.
func copyVaultProperties(p driver.KVVaultProperties) driver.KVVaultProperties {
	out := p
	out.EnableRbacAuthorization = copyBool(p.EnableRbacAuthorization)
	out.EnabledForDeployment = copyBool(p.EnabledForDeployment)
	out.EnabledForDiskEncryption = copyBool(p.EnabledForDiskEncryption)
	out.EnabledForTemplateDeployment = copyBool(p.EnabledForTemplateDeployment)
	out.EnableSoftDelete = copyBool(p.EnableSoftDelete)
	out.EnablePurgeProtection = copyBool(p.EnablePurgeProtection)
	out.AccessPolicies = copyAccessPolicies(p.AccessPolicies)

	return out
}

func copyBool(in *bool) *bool {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func copyAccessPolicies(in []driver.KVAccessPolicy) []driver.KVAccessPolicy {
	if in == nil {
		return nil
	}

	out := make([]driver.KVAccessPolicy, len(in))
	for i := range in {
		out[i] = driver.KVAccessPolicy{
			TenantID:      in[i].TenantID,
			ObjectID:      in[i].ObjectID,
			ApplicationID: in[i].ApplicationID,
			Permissions: driver.KVAccessPermissions{
				Keys:         copyStrings(in[i].Permissions.Keys),
				Secrets:      copyStrings(in[i].Permissions.Secrets),
				Certificates: copyStrings(in[i].Permissions.Certificates),
				Storage:      copyStrings(in[i].Permissions.Storage),
			},
		}
	}

	return out
}

func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}

	out := make([]string, len(in))
	copy(out, in)

	return out
}
