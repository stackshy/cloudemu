package cosmosdb

import (
	"cmp"
	"context"
	"maps"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.CosmosAccounts = (*Mock)(nil)

const (
	reasonBadRequest = "BadRequest"

	// The staleness bounds Azure shows on every account that set none.
	defaultMaxIntervalSeconds = 5
	defaultMaxStalenessPrefix = 100

	// The periodic backup settings Azure shows on every account that set none.
	defaultBackupIntervalMinutes   = 240
	defaultBackupRetentionHours    = 8
	defaultBackupStorageRedundancy = "Geo"
)

// withAccountDefaults fills what an account did not set. It runs on read, so
// accounts from older saved states get the defaults too.
//
//nolint:gocritic // hugeParam: attrs mirrors the driver value type.
func withAccountDefaults(a driver.AccountAttributes) driver.AccountAttributes {
	a.Kind = cmp.Or(a.Kind, "GlobalDocumentDB")
	a.OfferType = cmp.Or(a.OfferType, "Standard")
	a.Location = cmp.Or(a.Location, "eastus")
	a.PublicNetworkAccess = cmp.Or(a.PublicNetworkAccess, "Enabled")

	cp := &a.ConsistencyPolicy
	cp.DefaultConsistencyLevel = cmp.Or(cp.DefaultConsistencyLevel, "Session")
	cp.MaxIntervalInSeconds = cmp.Or(cp.MaxIntervalInSeconds, defaultMaxIntervalSeconds)
	cp.MaxStalenessPrefix = cmp.Or(cp.MaxStalenessPrefix, defaultMaxStalenessPrefix)

	a.MinimalTLSVersion = cmp.Or(a.MinimalTLSVersion, "Tls12")

	bp := &a.BackupPolicy
	bp.Type = cmp.Or(bp.Type, "Periodic")

	if bp.Type == "Periodic" {
		bp.BackupIntervalInMinutes = cmp.Or(bp.BackupIntervalInMinutes, defaultBackupIntervalMinutes)
		bp.BackupRetentionIntervalInHours = cmp.Or(bp.BackupRetentionIntervalInHours, defaultBackupRetentionHours)
		bp.BackupStorageRedundancy = cmp.Or(bp.BackupStorageRedundancy, defaultBackupStorageRedundancy)
	}

	return a
}

// CheckAccount refuses a name that is no registered account.
//
//cloudemu:nointercept the router asks it for every request
func (m *Mock) CheckAccount(name string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.accountAttrs[name]; !ok {
		return cerrors.Newf(cerrors.NotFound, "The database account '%s' does not exist.", name)
	}

	return nil
}

// ownedElsewhere reports whether the account belongs to another subscription or
// resource group. An account without a subscription (created before it was
// stored) is matched on its group alone.
func (m *Mock) ownedElsewhere(name string, in scope.Scope) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a := m.accountAttrs[name]
	if a.Subscription != "" && !strings.EqualFold(a.Subscription, in.Subscription) {
		return true
	}

	return a.ResourceGroup != "" && !strings.EqualFold(a.ResourceGroup, in.ResourceGroup)
}

// CheckAccountName refuses the name of an account that is owned elsewhere.
//
//cloudemu:nointercept check before the intercepted CreateTable
func (m *Mock) CheckAccountName(_ context.Context, name string, in scope.Scope) error {
	if m.ownedElsewhere(name, in) {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonBadRequest,
			"Dns record for "+name+" under zone Document is already taken. Please use a different name for the account.")
	}

	return nil
}

// CheckAccountScope answers not found for an account that is owned elsewhere.
//
//cloudemu:nointercept check beside the intercepted DescribeTable
func (m *Mock) CheckAccountScope(_ context.Context, name string, in scope.Scope) error {
	if m.ownedElsewhere(name, in) {
		return cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.DocumentDB/databaseAccounts/%s' under resource group '%s' was not found.", name, in.ResourceGroup)
	}

	return nil
}

// RegenerateAccountKey replaces one of the four keys of an account.
func (m *Mock) RegenerateAccountKey(ctx context.Context, name, kind string) error {
	role := strings.ToLower(kind)

	switch role {
	case "primary", "secondary":
	case "primaryreadonly":
		role = "primary-readonly"
	case "secondaryreadonly":
		role = "secondary-readonly"
	default:
		return cerrors.NewReason(cerrors.InvalidArgument, reasonBadRequest,
			"Invalid keyKind '"+kind+"'. Valid values are primary, secondary, primaryReadonly and secondaryReadonly.")
	}

	_, err := m.UpdateTableAttributes(ctx, name, func(cur driver.AccountAttributes) driver.AccountAttributes {
		next := make(map[string]int, len(cur.KeyVersions)+1)
		maps.Copy(next, cur.KeyVersions)

		next[role]++

		updated := cur
		updated.KeyVersions = next

		return updated
	})

	return err
}
