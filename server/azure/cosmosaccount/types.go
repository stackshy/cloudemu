package cosmosaccount

// armAccountCreate is the subset of the ARM databaseAccounts create body the
// emulator reads. armcosmos's DatabaseAccountCreateUpdateParameters marshals to
// these JSON field names.
type armAccountCreate struct {
	Location   string                 `json:"location,omitempty"`
	Kind       string                 `json:"kind,omitempty"`
	Tags       map[string]string      `json:"tags,omitempty"`
	Properties *armAccountCreateProps `json:"properties,omitempty"`
}

type armAccountCreateProps struct {
	DatabaseAccountOfferType     string                `json:"databaseAccountOfferType,omitempty"`
	EnableFreeTier               bool                  `json:"enableFreeTier,omitempty"`
	Capabilities                 []armCapability       `json:"capabilities,omitempty"`
	Locations                    []armLocation         `json:"locations,omitempty"`
	EnableMultipleWriteLocations bool                  `json:"enableMultipleWriteLocations,omitempty"`
	EnableAutomaticFailover      bool                  `json:"enableAutomaticFailover,omitempty"`
	PublicNetworkAccess          string                `json:"publicNetworkAccess,omitempty"`
	ConsistencyPolicy            *armConsistencyPolicy `json:"consistencyPolicy,omitempty"`
	BackupPolicy                 *armBackupPolicy      `json:"backupPolicy,omitempty"`
	MinimalTLSVersion            string                `json:"minimalTlsVersion,omitempty"`

	DisableKeyBasedMetadataWriteAccess bool `json:"disableKeyBasedMetadataWriteAccess,omitempty"`
	DisableLocalAuth                   bool `json:"disableLocalAuth,omitempty"`
}

// armBackupPolicy is the ARM Cosmos backupPolicy shape: the mode in Type, with
// the settings of that mode nested under periodicModeProperties (Periodic) or
// continuousModeProperties (Continuous).
type armBackupPolicy struct {
	Type                     string                       `json:"type,omitempty"`
	PeriodicModeProperties   *armPeriodicModeProperties   `json:"periodicModeProperties,omitempty"`
	ContinuousModeProperties *armContinuousModeProperties `json:"continuousModeProperties,omitempty"`
}

type armPeriodicModeProperties struct {
	BackupIntervalInMinutes        int32  `json:"backupIntervalInMinutes,omitempty"`
	BackupRetentionIntervalInHours int32  `json:"backupRetentionIntervalInHours,omitempty"`
	BackupStorageRedundancy        string `json:"backupStorageRedundancy,omitempty"`
}

type armContinuousModeProperties struct {
	Tier string `json:"tier,omitempty"`
}

// armConsistencyPolicy is the ARM Cosmos consistencyPolicy shape. The staleness
// bounds are meaningful only for the BoundedStaleness level.
type armConsistencyPolicy struct {
	DefaultConsistencyLevel string `json:"defaultConsistencyLevel,omitempty"`
	MaxIntervalInSeconds    int32  `json:"maxIntervalInSeconds,omitempty"`
	MaxStalenessPrefix      int64  `json:"maxStalenessPrefix,omitempty"`
}

// armCapability is the ARM capability shape ([{name}]).
type armCapability struct {
	Name string `json:"name,omitempty"`
}

// armAccountUpdate is the ARM databaseAccounts PATCH body
// (DatabaseAccountUpdateParameters). Unlike armAccountCreate, every field must
// be optional and distinguishable from "not present" on decode: real Azure's
// update type has no "kind" field at all (kind is immutable after create), and
// EnableMultipleWriteLocations/ConsistencyPolicy/etc. use pointers here so a
// PATCH that omits them doesn't reset them.
type armAccountUpdate struct {
	Location   string                 `json:"location,omitempty"`
	Tags       map[string]string      `json:"tags,omitempty"`
	Properties *armAccountUpdateProps `json:"properties,omitempty"`
}

// armAccountUpdateProps is the settable subset of
// DatabaseAccountUpdateProperties the emulator tracks.
type armAccountUpdateProps struct {
	Capabilities                 []armCapability       `json:"capabilities,omitempty"`
	Locations                    []armLocation         `json:"locations,omitempty"`
	EnableMultipleWriteLocations *bool                 `json:"enableMultipleWriteLocations,omitempty"`
	EnableAutomaticFailover      *bool                 `json:"enableAutomaticFailover,omitempty"`
	PublicNetworkAccess          *string               `json:"publicNetworkAccess,omitempty"`
	ConsistencyPolicy            *armConsistencyPolicy `json:"consistencyPolicy,omitempty"`
	BackupPolicy                 *armBackupPolicy      `json:"backupPolicy,omitempty"`
	MinimalTLSVersion            *string               `json:"minimalTlsVersion,omitempty"`

	DisableKeyBasedMetadataWriteAccess *bool `json:"disableKeyBasedMetadataWriteAccess,omitempty"`
	DisableLocalAuth                   *bool `json:"disableLocalAuth,omitempty"`
}

// armAccount is the ARM databaseAccounts wire shape returned on create/get.
type armAccount struct {
	ID         string            `json:"id,omitempty"`
	Name       string            `json:"name,omitempty"`
	Type       string            `json:"type,omitempty"`
	Location   string            `json:"location,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties *armAccountProps  `json:"properties,omitempty"`
}

type armAccountProps struct {
	DatabaseAccountOfferType string `json:"databaseAccountOfferType,omitempty"`
	// The boolean/network toggles carry no omitempty: real Azure always returns
	// them (as false / "Enabled" defaults), and a caller (Terraform in
	// particular) reads them back on every refresh. Emitting them from the
	// handler makes them authoritative, so the property-echo overlay never has to
	// synthesize them (and can no longer leave a stale value behind when one is
	// PATCHed back to its zero value).
	EnableFreeTier               bool                  `json:"enableFreeTier"`
	EnableAutomaticFailover      bool                  `json:"enableAutomaticFailover"`
	EnableMultipleWriteLocations bool                  `json:"enableMultipleWriteLocations"`
	PublicNetworkAccess          string                `json:"publicNetworkAccess,omitempty"`
	Capabilities                 []armCapability       `json:"capabilities,omitempty"`
	ProvisioningState            string                `json:"provisioningState,omitempty"`
	DocumentEndpoint             string                `json:"documentEndpoint,omitempty"`
	Locations                    []armLocation         `json:"locations,omitempty"`
	ReadLocations                []armLocation         `json:"readLocations,omitempty"`
	WriteLocations               []armLocation         `json:"writeLocations,omitempty"`
	FailoverPolicies             []armFailover         `json:"failoverPolicies,omitempty"`
	ConsistencyPolicy            *armConsistencyPolicy `json:"consistencyPolicy,omitempty"`
	BackupPolicy                 *armBackupPolicy      `json:"backupPolicy,omitempty"`
	MinimalTLSVersion            string                `json:"minimalTlsVersion,omitempty"`

	DisableKeyBasedMetadataWriteAccess bool `json:"disableKeyBasedMetadataWriteAccess"`
	DisableLocalAuth                   bool `json:"disableLocalAuth"`
}

// armLocation is a region entry in a database account's location arrays.
type armLocation struct {
	ID                string `json:"id,omitempty"`
	LocationName      string `json:"locationName,omitempty"`
	DocumentEndpoint  string `json:"documentEndpoint,omitempty"`
	ProvisioningState string `json:"provisioningState,omitempty"`
	FailoverPriority  int32  `json:"failoverPriority"`
	IsZoneRedundant   bool   `json:"isZoneRedundant"`
}

// armFailover is an entry in the account failoverPolicies array.
type armFailover struct {
	ID               string `json:"id,omitempty"`
	LocationName     string `json:"locationName,omitempty"`
	FailoverPriority int32  `json:"failoverPriority"`
}

// armAccountList is the {value:[...]} envelope for List / ListByResourceGroup.
type armAccountList struct {
	Value []armAccount `json:"value"`
}

// armListKeysResult is the DatabaseAccountListKeysResult wire shape.
type armListKeysResult struct {
	PrimaryMasterKey           string `json:"primaryMasterKey"`
	SecondaryMasterKey         string `json:"secondaryMasterKey"`
	PrimaryReadonlyMasterKey   string `json:"primaryReadonlyMasterKey"`
	SecondaryReadonlyMasterKey string `json:"secondaryReadonlyMasterKey"`
}

// armReadOnlyKeysResult is the DatabaseAccountListReadOnlyKeysResult shape.
type armReadOnlyKeysResult struct {
	PrimaryReadonlyMasterKey   string `json:"primaryReadonlyMasterKey"`
	SecondaryReadonlyMasterKey string `json:"secondaryReadonlyMasterKey"`
}

// armConnectionString is one entry in a ListConnectionStrings result.
type armConnectionString struct {
	ConnectionString string `json:"connectionString"`
	Description      string `json:"description"`
	KeyKind          string `json:"keyKind"`
	Type             string `json:"type"`
}

// armConnectionStringsResult is the DatabaseAccountListConnectionStringsResult
// wire shape.
type armConnectionStringsResult struct {
	ConnectionStrings []armConnectionString `json:"connectionStrings"`
}

// armRegenerateKey is the DatabaseAccountRegenerateKeyParameters request body.
type armRegenerateKey struct {
	KeyKind string `json:"keyKind"`
}

// armFailoverPolicies is the FailoverPriorityChange request body: the new
// ordering of regions by failover priority.
type armFailoverPolicies struct {
	FailoverPolicies []armFailover `json:"failoverPolicies"`
}
