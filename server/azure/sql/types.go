package sql

import (
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// armServer is the JSON shape Azure ARM expects for Microsoft.Sql/servers.
type armServer struct {
	ID         string                  `json:"id,omitempty"`
	Name       string                  `json:"name,omitempty"`
	Type       string                  `json:"type,omitempty"`
	Location   string                  `json:"location,omitempty"`
	Tags       map[string]string       `json:"tags,omitempty"`
	Identity   *azureidentity.Identity `json:"identity,omitempty"`
	Properties *armServerProps         `json:"properties,omitempty"`
}

type armServerProps struct {
	AdministratorLogin            string                          `json:"administratorLogin,omitempty"`
	AdministratorLoginPassword    string                          `json:"administratorLoginPassword,omitempty"`
	Administrators                *armServerExternalAdministrator `json:"administrators,omitempty"`
	Version                       string                          `json:"version,omitempty"`
	State                         string                          `json:"state,omitempty"`
	FullyQualifiedDomainName      string                          `json:"fullyQualifiedDomainName,omitempty"`
	MinimalTLSVersion             string                          `json:"minimalTlsVersion,omitempty"`
	PublicNetworkAccess           string                          `json:"publicNetworkAccess,omitempty"`
	RestrictOutboundNetworkAccess string                          `json:"restrictOutboundNetworkAccess,omitempty"`
	PrimaryUserAssignedIdentityID string                          `json:"primaryUserAssignedIdentityId,omitempty"`
}

type armServerExternalAdministrator struct {
	AdministratorType         string `json:"administratorType,omitempty"`
	AzureADOnlyAuthentication *bool  `json:"azureADOnlyAuthentication,omitempty"`
	Login                     string `json:"login,omitempty"`
	PrincipalType             string `json:"principalType,omitempty"`
	SID                       string `json:"sid,omitempty"`
	TenantID                  string `json:"tenantId,omitempty"`
}

// armDatabase is the JSON shape Azure ARM expects for
// Microsoft.Sql/servers/databases.
type armDatabase struct {
	ID         string                  `json:"id,omitempty"`
	Name       string                  `json:"name,omitempty"`
	Type       string                  `json:"type,omitempty"`
	Location   string                  `json:"location,omitempty"`
	Tags       map[string]string       `json:"tags,omitempty"`
	SKU        *armSKU                 `json:"sku,omitempty"`
	Identity   *azureidentity.Identity `json:"identity,omitempty"`
	Properties *armDatabaseProps       `json:"properties,omitempty"`
}

type armSKU struct {
	Name     string `json:"name,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Family   string `json:"family,omitempty"`
	Capacity int    `json:"capacity,omitempty"`
}

type armDatabaseProps struct {
	Status                           string  `json:"status,omitempty"`
	CreateMode                       string  `json:"createMode,omitempty"`
	SourceDatabaseID                 string  `json:"sourceDatabaseId,omitempty"`
	RestorePointInTime               string  `json:"restorePointInTime,omitempty"`
	MaxSizeBytes                     int64   `json:"maxSizeBytes,omitempty"`
	Collation                        string  `json:"collation,omitempty"`
	DatabaseID                       string  `json:"databaseId,omitempty"`
	CurrentServiceObjectiveName      string  `json:"currentServiceObjectiveName,omitempty"`
	CurrentSKU                       *armSKU `json:"currentSku,omitempty"`
	ReadScale                        string  `json:"readScale,omitempty"`
	RequestedBackupStorageRedundancy string  `json:"requestedBackupStorageRedundancy,omitempty"`
	CurrentBackupStorageRedundancy   string  `json:"currentBackupStorageRedundancy,omitempty"`
	ZoneRedundant                    *bool   `json:"zoneRedundant,omitempty"`
	// ElasticPoolID is a pointer (not a plain string) so a PATCH can distinguish
	// an omitted field from an explicit "": real Azure SQL removes a database
	// from its elastic pool when elasticPoolId is set to "" in the request body,
	// which must not be conflated with the field being absent (leave unchanged).
	ElasticPoolID *string `json:"elasticPoolId,omitempty"`
}

// armList is the ARM list-response envelope.
type armList[T any] struct {
	Value    []T    `json:"value"`
	NextLink string `json:"nextLink,omitempty"`
}

// toARMServer converts a portable Cluster (logical server) to ARM JSON.
func toARMServer(cluster *rdsdriver.Cluster, subscription, resourceGroup string) armServer {
	var administrators *armServerExternalAdministrator

	if cluster.AzureADOnlyAuthentication || cluster.AzureADAdministrator != nil {
		adminOnly := cluster.AzureADOnlyAuthentication
		administrators = &armServerExternalAdministrator{
			AzureADOnlyAuthentication: boolPtr(adminOnly),
		}

		if cluster.AzureADAdministrator != nil {
			administrators.AdministratorType = cluster.AzureADAdministrator.AdministratorType
			administrators.Login = cluster.AzureADAdministrator.Login
			administrators.PrincipalType = cluster.AzureADAdministrator.PrincipalType
			administrators.SID = cluster.AzureADAdministrator.SID
			administrators.TenantID = cluster.AzureADAdministrator.TenantID
		}
	}

	return armServer{
		ID:       armServerID(subscription, resourceGroup, cluster.ID),
		Name:     cluster.ID,
		Type:     providerName + "/servers",
		Location: cluster.Location,
		Tags:     cluster.Tags,
		Identity: cluster.Identity,
		Properties: &armServerProps{
			AdministratorLogin:            cluster.MasterUsername,
			Administrators:                administrators,
			Version:                       cluster.EngineVersion,
			State:                         "Ready",
			FullyQualifiedDomainName:      cluster.Endpoint,
			MinimalTLSVersion:             cluster.MinimalTLSVersion,
			PublicNetworkAccess:           cluster.PublicNetworkAccess,
			RestrictOutboundNetworkAccess: cluster.RestrictOutboundNetworkAccess,
			PrimaryUserAssignedIdentityID: cluster.PrimaryUserAssignedIdentityID,
		},
	}
}

// toARMDatabase converts a portable Database (Databases capability) to ARM JSON.
// SKU.name plus properties.currentSku / zoneRedundant are echoed so SKU/tier
// and HA are observable to both the armsql SDK and Resource Graph discovery.
func toARMDatabase(db *rdsdriver.Database, rp *azurearm.ResourcePath) armDatabase {
	zoneRedundant := db.ZoneRedundant

	// Echo elasticPoolId only when the database is actually in a pool, matching
	// the historical omitempty-on-empty-string behavior: a standalone database's
	// response carries no elasticPoolId field at all.
	var elasticPoolID *string
	if db.ElasticPoolID != "" {
		elasticPoolID = &db.ElasticPoolID
	}

	sku := databaseSKU(db)

	return armDatabase{
		ID:       armDatabaseID(rp.Subscription, rp.ResourceGroup, db.Server, db.Name),
		Name:     db.Name,
		Type:     providerName + "/servers/databases",
		Location: db.Location,
		Tags:     db.Tags,
		SKU:      sku,
		Identity: db.Identity,
		Properties: &armDatabaseProps{
			Status:                           db.Status,
			Collation:                        db.Collation,
			DatabaseID:                       databaseGUID(db),
			CurrentServiceObjectiveName:      db.SKUName,
			CurrentSKU:                       databaseSKU(db),
			MaxSizeBytes:                     db.MaxSizeBytes,
			ReadScale:                        db.ReadScale,
			RequestedBackupStorageRedundancy: db.BackupStorageRedundancy,
			CurrentBackupStorageRedundancy:   db.BackupStorageRedundancy,
			ZoneRedundant:                    &zoneRedundant,
			ElasticPoolID:                    elasticPoolID,
		},
	}
}

// databaseSKU builds the ARM sku object for a database. The provider stores the
// resolved tier, family, and capacity on create/update; legacy snapshots without
// a stored family fall back to deriving it from the sku name. Real Azure reports
// family for vCore databases and omits it for the DTU model.
func databaseSKU(db *rdsdriver.Database) *armSKU {
	_, family, _ := rdsdriver.ParseAzureSQLSKU(db.SKUName)
	if db.SKUFamily != "" {
		family = db.SKUFamily
	}

	return &armSKU{
		Name:     db.SKUName,
		Tier:     db.SKUTier,
		Family:   family,
		Capacity: db.SKUCapacity,
	}
}

// databaseGUID derives the stable, GUID-shaped databaseId Azure reports for a
// database. Real Azure's databaseId is an intrinsic GUID, not a resource path,
// so it is seeded from the database's server/name (stable across reads,
// distinct per database) rather than reusing db.ARN, whose region-based ARN
// leaks us-east-1 into the value.
func databaseGUID(db *rdsdriver.Database) string {
	return idgen.SyntheticGUID(db.Server + "/" + db.Name)
}

func armServerID(subscription, resourceGroup, server string) string {
	return "/subscriptions/" + subscription +
		"/resourceGroups/" + resourceGroup +
		"/providers/" + providerName + "/servers/" + server
}

func armDatabaseID(subscription, resourceGroup, server, database string) string {
	return armServerID(subscription, resourceGroup, server) + "/databases/" + database
}
