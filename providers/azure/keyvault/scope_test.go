package keyvault

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func scopedVault(name string, at scope.Scope) driver.KVVaultConfig {
	return driver.KVVaultConfig{Name: name, Scope: at, Properties: driver.KVVaultProperties{TenantID: "t"}}
}

func TestVaultRulesOfTheResourceGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	home := scope.Scope{Subscription: "s", ResourceGroup: "rg"}
	other := scope.Scope{Subscription: "s", ResourceGroup: "other"}
	keep := func(*driver.KVVaultInfo) error { return nil }

	if _, err := m.CreateOrUpdateVault(ctx, scopedVault("first-kv", home)); err != nil {
		t.Fatal(err)
	}

	info, err := m.GetVaultInScope(ctx, "first-kv", home)
	if err != nil || info.Location != "eastus" || info.Properties.SKU.Family != "A" || info.Properties.SKU.Name != "standard" {
		t.Fatalf("vault = %+v %v, want the default location and SKU", info, err)
	}

	const outside = "vault first-kv not found in resource group other"

	rows := []struct {
		name, reason, message string
		code                  errors.Code
		call                  func() error
	}{
		{"get", "", outside, errors.NotFound, func() error { _, err := m.GetVaultInScope(ctx, "first-kv", other); return err }},
		{"update", "", outside, errors.NotFound, func() error { _, err := m.UpdateVaultInScope(ctx, "first-kv", other, keep); return err }},
		{"policies", "", outside, errors.NotFound, func() error {
			_, _, err := m.AccessPolicyVault(ctx, "first-kv", other, "Add")
			return err
		}},
		{"policy kind", "BadRequest", "The access policy update kind 'Merge' is invalid. Valid values are add, replace and remove.",
			errors.InvalidArgument, func() error {
				_, _, err := m.AccessPolicyVault(ctx, "ghost", home, "Merge")
				return err
			}},
		{"move", "Conflict", "vault first-kv already exists in another resource group", errors.FailedPrecondition, func() error {
			_, err := m.CreateOrUpdateVault(ctx, scopedVault("first-kv", other))
			return err
		}},
		{"name", "VaultNameNotValid", "The vault name 'a--b' is invalid. The name must be 3-24 characters of letters, digits and hyphens, " +
			"start with a letter, end with a letter or digit and have no consecutive hyphens.", errors.InvalidArgument, func() error {
			_, err := m.CreateOrUpdateVault(ctx, scopedVault("a--b", home))
			return err
		}},
		{"import", "", "Certificate value is required.", errors.InvalidArgument, func() error {
			_, err := m.ImportCertificate(ctx, "first-kv", "c", &driver.KVImportCertificateParams{})
			return err
		}},
		{"managed HSM", "", "The Resource 'Microsoft.KeyVault/deletedManagedHSMs/h' was not found.", errors.NotFound, func() error {
			return m.CheckDeletedManagedHSM(ctx, "h")
		}},
	}

	for _, tc := range rows {
		err := tc.call()
		if errors.GetCode(err) != tc.code || errors.ReasonOf(err) != tc.reason || errors.Message(err) != tc.message {
			t.Errorf("%s: err = %v (reason %q), want %v %q (reason %q)", tc.name, err, errors.ReasonOf(err), tc.code, tc.message, tc.reason)
		}
	}
}

func TestSoftDeletedVaultHasNoDataPlane(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateOrUpdateVault(ctx, scopedVault("first-kv", scope.Scope{})); err != nil {
		t.Fatal(err)
	}

	if m.IsVaultSoftDeleted("first-kv") {
		t.Fatal("a live vault is soft-deleted")
	}

	if err := m.DeleteVault(ctx, "first-kv"); err != nil {
		t.Fatal(err)
	}

	if !m.IsVaultSoftDeleted("first-kv") {
		t.Error("the deleted vault is not soft-deleted")
	}

	err := m.SoftDeletedVaultError("first-kv")
	if errors.ReasonOf(err) != "VaultNotFound" || errors.Message(err) != "The vault 'first-kv' is deleted." {
		t.Errorf("deleted vault: err = %v, want VaultNotFound", err)
	}
}

func TestRestoreFillsVaultDefaults(t *testing.T) {
	m := newTestMock()

	seg := snapshot.Segment{State: []byte(`{"armVaults":{"first-kv":{"Name":"first-kv"}}}`)}
	if err := m.Restore(context.Background(), seg); err != nil {
		t.Fatal(err)
	}

	info, err := m.GetVault(context.Background(), "first-kv")
	if err != nil || info.Location != "eastus" || info.Properties.SKU.Name != "standard" {
		t.Errorf("restored vault = %+v %v, want the defaults filled", info, err)
	}
}
