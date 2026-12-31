package keyvault

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newClockedMock() (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(fc))), fc
}

func plainVault(name string) driver.KVVaultConfig {
	cfg := sampleVaultConfig(name, "s1", "rg")
	cfg.Properties.EnablePurgeProtection = nil
	cfg.Properties.SoftDeleteRetentionInDays = 7

	return cfg
}

func TestDeleteVaultSoftDeletesAndReservesName(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	_, err = m.GetVault(ctx, "kv1")
	assert.True(t, errors.IsNotFound(err))

	dv, err := m.GetDeletedVault(ctx, "s1", "West US 2", "kv1")
	require.NoError(t, err)
	assert.Equal(t, dv.DeletionDate.AddDate(0, 0, 7), dv.ScheduledPurgeDate)

	_, err = m.GetDeletedVault(ctx, "other-sub", "westus2", "kv1")
	assert.True(t, errors.IsNotFound(err))

	_, err = m.GetDeletedVault(ctx, "s1", "eastus", "kv1")
	assert.True(t, errors.IsNotFound(err), "wrong location")

	_, err = m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	assert.True(t, errors.IsAlreadyExists(err))
}

func TestPurgeThenRecreateDoesNotInheritContents(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	_, err = m.SetKeyVaultSecret(ctx, "kv1", "s", enabledSecret())
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	_, err = m.GetKeyVaultSecret(ctx, "kv1", "s", "")
	assert.Error(t, err, "a deleted vault serves no data")

	require.NoError(t, m.PurgeDeletedVault(ctx, "s1", "westus2", "kv1"))

	list, err := m.ListDeletedVaults(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)

	_, err = m.GetKeyVaultSecret(ctx, "kv1", "s", "")
	assert.Error(t, err, "recreated vault inherited the purged vault's secret")
}

func TestRecoverRestoresContents(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	_, err = m.SetKeyVaultSecret(ctx, "kv1", "s", enabledSecret())
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	cfg := plainVault("kv1")
	cfg.Properties.CreateMode = driver.KVCreateModeRecover
	info, err := m.CreateOrUpdateVault(ctx, cfg)
	require.NoError(t, err)
	assert.Empty(t, info.Properties.CreateMode, "createMode is create-time only")

	_, err = m.GetKeyVaultSecret(ctx, "kv1", "s", "")
	require.NoError(t, err, "recover must bring the secret back")

	_, err = m.GetDeletedVault(ctx, "s1", "westus2", "kv1")
	assert.True(t, errors.IsNotFound(err))

	cfg.Name = "never-deleted"
	_, err = m.CreateOrUpdateVault(ctx, cfg)
	assert.True(t, errors.IsNotFound(err))
}

func TestRecoverKeepsPurgeProtection(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	cfg := plainVault("kv1")
	cfg.Properties.EnablePurgeProtection = boolPtr(true)
	_, err := m.CreateOrUpdateVault(ctx, cfg)
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	cfg.Properties.CreateMode = driver.KVCreateModeRecover
	cfg.Properties.EnablePurgeProtection = boolPtr(false)
	_, err = m.CreateOrUpdateVault(ctx, cfg)
	assert.True(t, errors.IsInvalidArgument(err), "purge protection cannot be turned off by a recover")

	_, err = m.GetDeletedVault(ctx, "s1", "westus2", "kv1")
	require.NoError(t, err, "a refused recover keeps the deleted vault")

	cfg.Properties.EnablePurgeProtection = nil
	info, err := m.CreateOrUpdateVault(ctx, cfg)
	require.NoError(t, err)
	require.NotNil(t, info.Properties.EnablePurgeProtection)
	assert.True(t, *info.Properties.EnablePurgeProtection)
}

func TestPurgeProtectionHoldsUntilRetentionElapses(t *testing.T) {
	ctx := context.Background()
	m, fc := newClockedMock()

	cfg := plainVault("kv1")
	cfg.Properties.EnablePurgeProtection = boolPtr(true)
	_, err := m.CreateOrUpdateVault(ctx, cfg)
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	err = m.PurgeDeletedVault(ctx, "s1", "westus2", "kv1")
	assert.True(t, errors.IsFailedPrecondition(err))

	fc.Advance(6 * 24 * time.Hour)
	assert.True(t, errors.IsFailedPrecondition(m.PurgeDeletedVault(ctx, "s1", "westus2", "kv1")))

	fc.Advance(2 * 24 * time.Hour)

	_, err = m.GetDeletedVault(ctx, "s1", "westus2", "kv1")
	assert.True(t, errors.IsNotFound(err), "retention elapsed: the vault is gone")

	_, err = m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	assert.NoError(t, err)
}

func TestDeletedVaultsSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	_, err = m.SetKeyVaultSecret(ctx, "kv1", "s", enabledSecret())
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	m2, _ := newClockedMock()
	require.NoError(t, m2.Restore(ctx, data))

	cfg := plainVault("kv1")
	cfg.Properties.CreateMode = driver.KVCreateModeRecover
	_, err = m2.CreateOrUpdateVault(ctx, cfg)
	require.NoError(t, err)

	_, err = m2.GetKeyVaultSecret(ctx, "kv1", "s", "")
	assert.NoError(t, err)
}

func TestRecoverRestoresCertificates(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	created, err := m.CreateCertificate(ctx, "kv1", "cert", createParams())
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))

	cfg := plainVault("kv1")
	cfg.Properties.CreateMode = driver.KVCreateModeRecover
	_, err = m.CreateOrUpdateVault(ctx, cfg)
	require.NoError(t, err)

	got, err := m.GetCertificate(ctx, "kv1", "cert", "")
	require.NoError(t, err, "recover must bring the certificate back")
	assert.Equal(t, created.Version, got.Version)
	assert.Equal(t, created.CER, got.CER)
}

func TestSnapshotKeepsCertificates(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	created, err := m.CreateCertificate(ctx, "kv1", "cert", createParams())
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	m2, _ := newClockedMock()
	require.NoError(t, m2.Restore(ctx, data))

	got, err := m2.GetCertificate(ctx, "kv1", "cert", "")
	require.NoError(t, err)
	assert.Equal(t, created.Version, got.Version)
}

func TestWriteAfterDeleteDoesNotSurvivePurge(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	require.NoError(t, m.DeleteVault(ctx, "kv1"))
	assert.True(t, m.IsVaultSoftDeleted("kv1"))

	_, err = m.SetKeyVaultSecret(ctx, "kv1", "late", enabledSecret())
	require.NoError(t, err)

	require.NoError(t, m.PurgeDeletedVault(ctx, "s1", "westus2", "kv1"))
	assert.False(t, m.IsVaultSoftDeleted("kv1"))

	_, err = m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)

	_, err = m.GetKeyVaultSecret(ctx, "kv1", "late", "")
	assert.Error(t, err, "a secret written after delete leaked into the re-created vault")
}

func TestPurgeResourceGroupSoftDeletesVaults(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	_, err := m.CreateOrUpdateVault(ctx, plainVault("kv1"))
	require.NoError(t, err)
	require.NoError(t, m.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg"}))

	_, err = m.GetVault(ctx, "kv1")
	assert.True(t, errors.IsNotFound(err))

	_, err = m.GetDeletedVault(ctx, "s1", "westus2", "kv1")
	assert.NoError(t, err, "a resource-group delete soft-deletes its vaults")
}
