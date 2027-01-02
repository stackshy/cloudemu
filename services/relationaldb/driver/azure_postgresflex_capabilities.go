package driver

import "context"

// PostgresFlexLocationCapability describes the Azure Database for PostgreSQL
// Flexible Server capabilities available in one location. It covers the current
// edition, SKU, storage, feature and version catalog while retaining the
// location-level flags consumed by older Azure PostgreSQL SDKs.
type PostgresFlexLocationCapability struct {
	Name                                 string
	Status                               string
	GeoBackupSupported                   bool
	ZoneRedundantHaSupported             bool
	ZoneRedundantHaAndGeoBackupSupported bool
	SupportedHAMode                      []string
	SupportedFeatures                    []PostgresFlexFeatureCapability
	SupportedServerEditions              []PostgresFlexEditionCapability
	SupportedServerVersions              []PostgresFlexServerVersionCapability
}

// PostgresFlexFeatureCapability is a feature and its Enabled or Disabled state
// in a location.
type PostgresFlexFeatureCapability struct {
	Name   string
	Status string
}

// PostgresFlexEditionCapability is one PostgreSQL Flexible Server compute tier
// and the server SKUs and storage editions it supports.
type PostgresFlexEditionCapability struct {
	Name                     string
	Status                   string
	DefaultSKUName           string
	SupportedServerSKUs      []PostgresFlexSKUCapability
	SupportedStorageEditions []PostgresFlexStorageEditionCapability
}

// PostgresFlexSKUCapability is one compute SKU available in an edition.
type PostgresFlexSKUCapability struct {
	Name                      string
	Status                    string
	VCores                    int
	SupportedIOPS             int
	SupportedMemoryPerVcoreMB int
	SupportedZones            []string
	SupportedHAMode           []string
}

// PostgresFlexStorageEditionCapability is one storage edition and its allowed
// sizes and throughput characteristics.
type PostgresFlexStorageEditionCapability struct {
	Name                 string
	Status               string
	DefaultStorageSizeMB int
	SupportedStorageMB   []PostgresFlexStorageMBCapability
}

// PostgresFlexStorageMBCapability is one storage size and its IOPS and
// throughput limits.
type PostgresFlexStorageMBCapability struct {
	Name                       string
	Status                     string
	StorageSizeMB              int
	SupportedIOPS              int
	SupportedMaximumIOPS       int
	MaximumStorageSizeMB       int
	SupportedThroughput        int
	SupportedMaximumThroughput int
	DefaultIOPSTier            string
	SupportedIOPSTiers         []PostgresFlexIOPSTierCapability
}

// PostgresFlexIOPSTierCapability is one storage IOPS performance tier.
type PostgresFlexIOPSTierCapability struct {
	Name string
	IOPS int
}

// PostgresFlexServerVersionCapability is one supported PostgreSQL server
// version and the later versions it can be upgraded to.
type PostgresFlexServerVersionCapability struct {
	Name                       string
	Status                     string
	SupportedFeatures          []PostgresFlexFeatureCapability
	SupportedVersionsToUpgrade []string
}

// PostgresFlexLocationCapabilities is an OPTIONAL capability for discovering
// the PostgreSQL Flexible Server catalog Microsoft.DBforPostgreSQL offers in a
// location. It is discovered by type assertion and kept separate from
// RelationalDB so drivers without this catalog are unaffected.
type PostgresFlexLocationCapabilities interface {
	GetLocationCapabilities(ctx context.Context, location string) (*PostgresFlexLocationCapability, error)
}
