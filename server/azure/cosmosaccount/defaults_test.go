// Real-user e2e regression test: an account created without backupPolicy or
// minimalTlsVersion must read back with Azure's defaults (a Periodic backup
// policy, 240 minutes / 8 hours / Geo redundancy, and Tls12), and values a
// caller does set must round-trip through create, PATCH and GET.
package cosmosaccount_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertBackupAndTLS checks the backupPolicy and minimalTlsVersion of an
// account's properties against the expected values.
func assertBackupAndTLS(
	t *testing.T, p *armcosmos.DatabaseAccountGetProperties,
	interval, retention int32, redundancy armcosmos.BackupStorageRedundancy, tls armcosmos.MinimalTLSVersion,
) {
	t.Helper()

	require.NotNil(t, p)
	require.NotNil(t, p.MinimalTLSVersion)
	assert.Equal(t, tls, *p.MinimalTLSVersion)

	policy, ok := p.BackupPolicy.(*armcosmos.PeriodicModeBackupPolicy)
	require.True(t, ok, "backupPolicy = %T, want PeriodicModeBackupPolicy", p.BackupPolicy)
	require.NotNil(t, policy.Type)
	assert.Equal(t, armcosmos.BackupPolicyTypePeriodic, *policy.Type)
	require.NotNil(t, policy.PeriodicModeProperties)

	props := policy.PeriodicModeProperties
	require.NotNil(t, props.BackupIntervalInMinutes)
	assert.Equal(t, interval, *props.BackupIntervalInMinutes)
	require.NotNil(t, props.BackupRetentionIntervalInHours)
	assert.Equal(t, retention, *props.BackupRetentionIntervalInHours)
	require.NotNil(t, props.BackupStorageRedundancy)
	assert.Equal(t, redundancy, *props.BackupStorageRedundancy)
}

// TestSDKDatabaseAccountBackupAndTLSDefaults asserts the defaults Azure shows
// on an account created with neither field, on create and on a later GET.
func TestSDKDatabaseAccountBackupAndTLSDefaults(t *testing.T) {
	ctx := context.Background()
	client := newDatabaseAccountsClient(t)

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "cosmos-def-bk", armcosmos.DatabaseAccountCreateUpdateParameters{
		Location: to.Ptr("eastus"),
		Properties: &armcosmos.DatabaseAccountCreateUpdateProperties{
			DatabaseAccountOfferType: to.Ptr("Standard"),
			Locations: []*armcosmos.Location{
				{LocationName: to.Ptr("eastus"), FailoverPriority: to.Ptr[int32](0)},
			},
		},
	}, nil)
	require.NoError(t, err)

	created, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assertBackupAndTLS(t, created.Properties, 240, 8, armcosmos.BackupStorageRedundancyGeo, armcosmos.MinimalTLSVersionTls12)

	got, err := client.Get(ctx, "rg-1", "cosmos-def-bk", nil)
	require.NoError(t, err)
	assertBackupAndTLS(t, got.Properties, 240, 8, armcosmos.BackupStorageRedundancyGeo, armcosmos.MinimalTLSVersionTls12)
}

// TestSDKDatabaseAccountBackupAndTLSRoundTrip asserts caller-set values
// survive create and GET, and a PATCH that changes only minimalTlsVersion
// leaves the backup policy untouched.
func TestSDKDatabaseAccountBackupAndTLSRoundTrip(t *testing.T) {
	ctx := context.Background()
	client := newDatabaseAccountsClient(t)

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "cosmos-bk", armcosmos.DatabaseAccountCreateUpdateParameters{
		Location: to.Ptr("eastus"),
		Properties: &armcosmos.DatabaseAccountCreateUpdateProperties{
			DatabaseAccountOfferType: to.Ptr("Standard"),
			Locations: []*armcosmos.Location{
				{LocationName: to.Ptr("eastus"), FailoverPriority: to.Ptr[int32](0)},
			},
			BackupPolicy: &armcosmos.PeriodicModeBackupPolicy{
				Type: to.Ptr(armcosmos.BackupPolicyTypePeriodic),
				PeriodicModeProperties: &armcosmos.PeriodicModeProperties{
					BackupIntervalInMinutes:        to.Ptr[int32](60),
					BackupRetentionIntervalInHours: to.Ptr[int32](24),
					BackupStorageRedundancy:        to.Ptr(armcosmos.BackupStorageRedundancyLocal),
				},
			},
			MinimalTLSVersion: to.Ptr(armcosmos.MinimalTLSVersionTls11),
		},
	}, nil)
	require.NoError(t, err)

	created, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assertBackupAndTLS(t, created.Properties, 60, 24, armcosmos.BackupStorageRedundancyLocal, armcosmos.MinimalTLSVersionTls11)

	updPoller, err := client.BeginUpdate(ctx, "rg-1", "cosmos-bk", armcosmos.DatabaseAccountUpdateParameters{
		Properties: &armcosmos.DatabaseAccountUpdateProperties{
			MinimalTLSVersion: to.Ptr(armcosmos.MinimalTLSVersionTls12),
		},
	}, nil)
	require.NoError(t, err)

	updated, err := updPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assertBackupAndTLS(t, updated.Properties, 60, 24, armcosmos.BackupStorageRedundancyLocal, armcosmos.MinimalTLSVersionTls12)

	got, err := client.Get(ctx, "rg-1", "cosmos-bk", nil)
	require.NoError(t, err)
	assertBackupAndTLS(t, got.Properties, 60, 24, armcosmos.BackupStorageRedundancyLocal, armcosmos.MinimalTLSVersionTls12)
}
