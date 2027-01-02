package postgresflex

import (
	"context"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	capabilityStatusAvailable = "Available"
	capabilityStatusDefault   = "Default"
	capabilityFeatureEnabled  = "Enabled"
	capabilityFeatureDisabled = "Disabled"
	reasonInvalidLocation     = "InvalidLocation"

	defaultBurstableSKU      = "Standard_B1ms"
	defaultGeneralPurposeSKU = "Standard_D4ads_v5"
	defaultMemorySKU         = "Standard_E4ads_v5"

	managedDiskName   = "ManagedDisk"
	managedDiskV2Name = "ManagedDiskV2"
	iopsTierNone      = "None"
	iopsTierP4        = "P4"
	iopsTierP6        = "P6"
	iopsTierP10       = "P10"
	iopsTierP15       = "P15"
	iopsTierP20       = "P20"
	iopsTierP30       = "P30"
	iopsTierP40       = "P40"
	iopsTierP50       = "P50"
	iopsTierP60       = "P60"
	iopsTierP70       = "P70"
	iopsTierP80       = "P80"

	burstableDefaultStorageSizeMB       = 32768
	generalPurposeDefaultStorageSizeMB  = 65536
	memoryOptimizedDefaultStorageSizeMB = 131072
	managedDiskCapacity                 = 12
	p60MinimumStorageSizeMB             = 8388608
)

// GetLocationCapabilities returns the PostgreSQL Flexible Server editions, SKUs,
// storage limits and versions available in a recognized Azure location. Each
// call returns a fresh value so callers can safely mutate their result.
func (*Mock) GetLocationCapabilities(
	_ context.Context, location string,
) (*rdsdriver.PostgresFlexLocationCapability, error) {
	if strings.TrimSpace(location) == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	if !subdriver.IsRegion(location) {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidLocation,
			"An invalid location was specified.")
	}

	location = subdriver.CanonicalLocation(location)

	return postgresFlexLocationCatalog(locationDisplayName(location)), nil
}

func locationDisplayName(location string) string {
	regions := subdriver.Regions()
	for i := range regions {
		if regions[i].Name == location {
			return regions[i].DisplayName
		}
	}

	return location
}

func postgresFlexLocationCatalog(name string) *rdsdriver.PostgresFlexLocationCapability {
	features := postgresFlexFeatures()
	versions := postgresFlexVersions(features)

	return &rdsdriver.PostgresFlexLocationCapability{
		Name:                                 name,
		Status:                               capabilityStatusAvailable,
		GeoBackupSupported:                   true,
		ZoneRedundantHaSupported:             true,
		ZoneRedundantHaAndGeoBackupSupported: true,
		SupportedHAMode: []string{
			rdsdriver.HAModeSameZone,
			rdsdriver.HAModeZoneRedundant,
		},
		SupportedFeatures:       features,
		SupportedServerEditions: postgresFlexEditions(),
		SupportedServerVersions: versions,
	}
}

func postgresFlexFeatures() []rdsdriver.PostgresFlexFeatureCapability {
	return []rdsdriver.PostgresFlexFeatureCapability{
		{Name: "OfferRestricted", Status: capabilityFeatureDisabled},
		{Name: "ZoneRedundantHa", Status: capabilityFeatureEnabled},
		{Name: "GeoBackup", Status: capabilityFeatureEnabled},
		{Name: "ZoneRedundantHaAndGeoBackup", Status: capabilityFeatureEnabled},
		{Name: "IndexTuning", Status: capabilityFeatureEnabled},
		{Name: "OnlineResize", Status: capabilityFeatureEnabled},
		{Name: "StorageAutoGrowth", Status: capabilityFeatureEnabled},
	}
}

func postgresFlexVersions(
	features []rdsdriver.PostgresFlexFeatureCapability,
) []rdsdriver.PostgresFlexServerVersionCapability {
	names := []string{"11", "12", "13", "14", "15", "16"}
	versions := make([]rdsdriver.PostgresFlexServerVersionCapability, 0, len(names))

	for i, name := range names {
		status := capabilityStatusAvailable
		if name == "16" {
			status = capabilityStatusDefault
		}

		upgradeTo := append([]string(nil), names[i+1:]...)
		versionFeatures := append([]rdsdriver.PostgresFlexFeatureCapability(nil), features...)

		versions = append(versions, rdsdriver.PostgresFlexServerVersionCapability{
			Name:                       name,
			Status:                     status,
			SupportedFeatures:          versionFeatures,
			SupportedVersionsToUpgrade: upgradeTo,
		})
	}

	return versions
}

func postgresFlexEditions() []rdsdriver.PostgresFlexEditionCapability {
	return []rdsdriver.PostgresFlexEditionCapability{
		postgresFlexBurstableEdition(),
		postgresFlexGeneralPurposeEdition(),
		postgresFlexMemoryOptimizedEdition(),
	}
}

type postgresFlexSKUSpec struct {
	name     string
	vCores   int
	iops     int
	memoryMB int
}

func postgresFlexBurstableEdition() rdsdriver.PostgresFlexEditionCapability {
	specs := []postgresFlexSKUSpec{
		{name: defaultBurstableSKU, vCores: 1, iops: 640, memoryMB: 2048},
		{name: "Standard_B2s", vCores: 2, iops: 1280, memoryMB: 2048},
		{name: "Standard_B2ms", vCores: 2, iops: 1920, memoryMB: 4096},
		{name: "Standard_B4ms", vCores: 4, iops: 2880, memoryMB: 4096},
		{name: "Standard_B8ms", vCores: 8, iops: 4320, memoryMB: 4096},
		{name: "Standard_B12ms", vCores: 12, iops: 4320, memoryMB: 4096},
		{name: "Standard_B16ms", vCores: 16, iops: 4320, memoryMB: 4096},
		{name: "Standard_B20ms", vCores: 20, iops: 4320, memoryMB: 4096},
	}

	return rdsdriver.PostgresFlexEditionCapability{
		Name:                     "Burstable",
		Status:                   capabilityStatusAvailable,
		DefaultSKUName:           defaultBurstableSKU,
		SupportedServerSKUs:      postgresFlexSKUs(specs),
		SupportedStorageEditions: postgresFlexStorageEditions(burstableDefaultStorageSizeMB),
	}
}

func postgresFlexGeneralPurposeEdition() rdsdriver.PostgresFlexEditionCapability {
	specs := []postgresFlexSKUSpec{
		{name: "Standard_D2s_v3", vCores: 2, iops: 3200, memoryMB: 4096},
		{name: "Standard_D4s_v3", vCores: 4, iops: 6400, memoryMB: 4096},
		{name: "Standard_D8s_v3", vCores: 8, iops: 12800, memoryMB: 4096},
		{name: "Standard_D16s_v3", vCores: 16, iops: 25600, memoryMB: 4096},
		{name: "Standard_D32s_v3", vCores: 32, iops: 51200, memoryMB: 4096},
		{name: "Standard_D48s_v3", vCores: 48, iops: 76800, memoryMB: 4096},
		{name: "Standard_D64s_v3", vCores: 64, iops: 80000, memoryMB: 4096},
		{name: "Standard_D2ds_v4", vCores: 2, iops: 3200, memoryMB: 4096},
		{name: "Standard_D4ds_v4", vCores: 4, iops: 6400, memoryMB: 4096},
		{name: "Standard_D8ds_v4", vCores: 8, iops: 12800, memoryMB: 4096},
		{name: "Standard_D16ds_v4", vCores: 16, iops: 25600, memoryMB: 4096},
		{name: "Standard_D32ds_v4", vCores: 32, iops: 51200, memoryMB: 4096},
		{name: "Standard_D48ds_v4", vCores: 48, iops: 76800, memoryMB: 4096},
		{name: "Standard_D64ds_v4", vCores: 64, iops: 80000, memoryMB: 4096},
		{name: "Standard_D2ads_v5", vCores: 2, iops: 3200, memoryMB: 4096},
		{name: defaultGeneralPurposeSKU, vCores: 4, iops: 6400, memoryMB: 4096},
		{name: "Standard_D8ads_v5", vCores: 8, iops: 12800, memoryMB: 4096},
		{name: "Standard_D16ads_v5", vCores: 16, iops: 25600, memoryMB: 4096},
		{name: "Standard_D32ads_v5", vCores: 32, iops: 51200, memoryMB: 4096},
		{name: "Standard_D48ads_v5", vCores: 48, iops: 76800, memoryMB: 4096},
		{name: "Standard_D64ads_v5", vCores: 64, iops: 80000, memoryMB: 4096},
		{name: "Standard_D96ads_v5", vCores: 96, iops: 80000, memoryMB: 4096},
		{name: "Standard_D2ds_v5", vCores: 2, iops: 3750, memoryMB: 4096},
		{name: "Standard_D4ds_v5", vCores: 4, iops: 6400, memoryMB: 4096},
		{name: "Standard_D8ds_v5", vCores: 8, iops: 12800, memoryMB: 4096},
		{name: "Standard_D16ds_v5", vCores: 16, iops: 25600, memoryMB: 4096},
		{name: "Standard_D32ds_v5", vCores: 32, iops: 51200, memoryMB: 4096},
		{name: "Standard_D48ds_v5", vCores: 48, iops: 76800, memoryMB: 4096},
		{name: "Standard_D64ds_v5", vCores: 64, iops: 80000, memoryMB: 4096},
		{name: "Standard_D96ds_v5", vCores: 96, iops: 80000, memoryMB: 4096},
	}

	return rdsdriver.PostgresFlexEditionCapability{
		Name:                     "GeneralPurpose",
		Status:                   capabilityStatusAvailable,
		DefaultSKUName:           defaultGeneralPurposeSKU,
		SupportedServerSKUs:      postgresFlexSKUs(specs),
		SupportedStorageEditions: postgresFlexStorageEditions(generalPurposeDefaultStorageSizeMB),
	}
}

func postgresFlexMemoryOptimizedEdition() rdsdriver.PostgresFlexEditionCapability {
	specs := []postgresFlexSKUSpec{
		{name: "Standard_E2s_v3", vCores: 2, iops: 3200, memoryMB: 8192},
		{name: "Standard_E4s_v3", vCores: 4, iops: 6400, memoryMB: 8192},
		{name: "Standard_E8s_v3", vCores: 8, iops: 12800, memoryMB: 8192},
		{name: "Standard_E16s_v3", vCores: 16, iops: 25600, memoryMB: 8192},
		{name: "Standard_E32s_v3", vCores: 32, iops: 32000, memoryMB: 8192},
		{name: "Standard_E48s_v3", vCores: 48, iops: 51200, memoryMB: 8192},
		{name: "Standard_E64s_v3", vCores: 64, iops: 76800, memoryMB: 6912},
		{name: "Standard_E2ds_v4", vCores: 2, iops: 3200, memoryMB: 8192},
		{name: "Standard_E4ds_v4", vCores: 4, iops: 6400, memoryMB: 8192},
		{name: "Standard_E8ds_v4", vCores: 8, iops: 12800, memoryMB: 8192},
		{name: "Standard_E16ds_v4", vCores: 16, iops: 25600, memoryMB: 8192},
		{name: "Standard_E20ds_v4", vCores: 20, iops: 32000, memoryMB: 8192},
		{name: "Standard_E32ds_v4", vCores: 32, iops: 51200, memoryMB: 8192},
		{name: "Standard_E48ds_v4", vCores: 48, iops: 76800, memoryMB: 8192},
		{name: "Standard_E64ds_v4", vCores: 64, iops: 80000, memoryMB: 6912},
		{name: "Standard_E2ads_v5", vCores: 2, iops: 3750, memoryMB: 8192},
		{name: defaultMemorySKU, vCores: 4, iops: 6400, memoryMB: 8192},
		{name: "Standard_E8ads_v5", vCores: 8, iops: 12800, memoryMB: 8192},
		{name: "Standard_E16ads_v5", vCores: 16, iops: 25600, memoryMB: 8192},
		{name: "Standard_E20ads_v5", vCores: 20, iops: 32000, memoryMB: 8192},
		{name: "Standard_E32ads_v5", vCores: 32, iops: 51200, memoryMB: 8192},
		{name: "Standard_E48ads_v5", vCores: 48, iops: 76800, memoryMB: 8192},
		{name: "Standard_E64ads_v5", vCores: 64, iops: 80000, memoryMB: 8192},
		{name: "Standard_E96ads_v5", vCores: 96, iops: 80000, memoryMB: 7168},
		{name: "Standard_E2ds_v5", vCores: 2, iops: 3750, memoryMB: 8192},
		{name: "Standard_E4ds_v5", vCores: 4, iops: 6400, memoryMB: 8192},
		{name: "Standard_E8ds_v5", vCores: 8, iops: 12800, memoryMB: 8192},
		{name: "Standard_E16ds_v5", vCores: 16, iops: 25600, memoryMB: 8192},
		{name: "Standard_E20ds_v5", vCores: 20, iops: 32000, memoryMB: 8192},
		{name: "Standard_E32ds_v5", vCores: 32, iops: 51200, memoryMB: 8192},
		{name: "Standard_E48ds_v5", vCores: 48, iops: 76800, memoryMB: 8192},
		{name: "Standard_E64ds_v5", vCores: 64, iops: 80000, memoryMB: 8192},
		{name: "Standard_E96ds_v5", vCores: 96, iops: 80000, memoryMB: 7168},
	}

	return rdsdriver.PostgresFlexEditionCapability{
		Name:                     "MemoryOptimized",
		Status:                   capabilityStatusAvailable,
		DefaultSKUName:           defaultMemorySKU,
		SupportedServerSKUs:      postgresFlexSKUs(specs),
		SupportedStorageEditions: postgresFlexStorageEditions(memoryOptimizedDefaultStorageSizeMB),
	}
}

func postgresFlexSKUs(specs []postgresFlexSKUSpec) []rdsdriver.PostgresFlexSKUCapability {
	skus := make([]rdsdriver.PostgresFlexSKUCapability, 0, len(specs))
	for i := range specs {
		skus = append(skus, rdsdriver.PostgresFlexSKUCapability{
			Name:                      specs[i].name,
			Status:                    capabilityStatusAvailable,
			VCores:                    specs[i].vCores,
			SupportedIOPS:             specs[i].iops,
			SupportedMemoryPerVcoreMB: specs[i].memoryMB,
			SupportedZones:            []string{"1", "2", "3"},
			SupportedHAMode: []string{
				rdsdriver.HAModeSameZone,
				rdsdriver.HAModeZoneRedundant,
			},
		})
	}

	return skus
}

func postgresFlexStorageEditions(
	defaultStorageSizeMB int,
) []rdsdriver.PostgresFlexStorageEditionCapability {
	managedDisks := make([]rdsdriver.PostgresFlexStorageMBCapability, 0, managedDiskCapacity)
	sizes := []struct {
		storageMB   int
		defaultTier string
	}{
		{32768, iopsTierP4},
		{65536, iopsTierP6},
		{131072, iopsTierP10},
		{262144, iopsTierP15},
		{524288, iopsTierP20},
		{1048576, iopsTierP30},
		{2097152, iopsTierP40},
		{4193280, iopsTierP50},
		{4194304, iopsTierP50},
		{8388608, iopsTierP60},
		{16777216, iopsTierP70},
		{33553408, iopsTierP80},
	}

	for i := range sizes {
		managedDisks = append(managedDisks,
			postgresFlexManagedDisk(sizes[i].storageMB, sizes[i].defaultTier))
	}

	return []rdsdriver.PostgresFlexStorageEditionCapability{
		{
			Name:                 managedDiskName,
			Status:               capabilityStatusAvailable,
			DefaultStorageSizeMB: defaultStorageSizeMB,
			SupportedStorageMB:   managedDisks,
		},
		{
			Name:                 managedDiskV2Name,
			Status:               capabilityStatusAvailable,
			DefaultStorageSizeMB: defaultStorageSizeMB,
			SupportedStorageMB: []rdsdriver.PostgresFlexStorageMBCapability{{
				Name:                       managedDiskV2Name,
				Status:                     capabilityStatusAvailable,
				StorageSizeMB:              32768,
				SupportedIOPS:              3000,
				SupportedMaximumIOPS:       80000,
				MaximumStorageSizeMB:       67108864,
				SupportedThroughput:        125,
				SupportedMaximumThroughput: 1200,
				DefaultIOPSTier:            iopsTierNone,
				SupportedIOPSTiers: []rdsdriver.PostgresFlexIOPSTierCapability{
					{Name: iopsTierNone, IOPS: 0},
				},
			}},
		},
	}
}

func postgresFlexManagedDisk(
	storageMB int, defaultTier string,
) rdsdriver.PostgresFlexStorageMBCapability {
	// Azure's managed disk tiers scale with the smallest offered disk. A
	// larger disk exposes only the default tier and tiers above it. P60 and
	// above are offered only on disks of at least 8 TiB.
	allTiers := []rdsdriver.PostgresFlexIOPSTierCapability{
		{Name: iopsTierP4, IOPS: 120},
		{Name: iopsTierP6, IOPS: 240},
		{Name: iopsTierP10, IOPS: 500},
		{Name: iopsTierP15, IOPS: 1100},
		{Name: iopsTierP20, IOPS: 2300},
		{Name: iopsTierP30, IOPS: 5000},
		{Name: iopsTierP40, IOPS: 7500},
		{Name: iopsTierP50, IOPS: 7500},
		{Name: iopsTierP60, IOPS: 16000},
		{Name: iopsTierP70, IOPS: 18000},
		{Name: iopsTierP80, IOPS: 20000},
	}

	lastTier := iopsTierP50
	if storageMB >= p60MinimumStorageSizeMB {
		lastTier = iopsTierP80
	}

	tiers := make([]rdsdriver.PostgresFlexIOPSTierCapability, 0, len(allTiers))
	iops := 0
	started := false

	for i := range allTiers {
		if !started && allTiers[i].Name == defaultTier {
			started = true
			iops = allTiers[i].IOPS
		}

		if started {
			tiers = append(tiers, allTiers[i])
		}

		if allTiers[i].Name == lastTier {
			break
		}
	}

	if iops == 0 {
		return rdsdriver.PostgresFlexStorageMBCapability{}
	}

	return rdsdriver.PostgresFlexStorageMBCapability{
		Name:               strconv.Itoa(storageMB),
		Status:             capabilityStatusAvailable,
		StorageSizeMB:      storageMB,
		SupportedIOPS:      iops,
		DefaultIOPSTier:    defaultTier,
		SupportedIOPSTiers: tiers,
	}
}
