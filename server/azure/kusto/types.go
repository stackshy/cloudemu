package kusto

import "time"

const (
	// provisioningSucceeded is the final provisioningState. Every response
	// carries it, so an SDK poller ends on the first one.
	provisioningSucceeded = "Succeeded"

	// kindReadWrite is the only database kind served.
	kindReadWrite = "ReadWrite"

	// ARM spells these segments capitalized in ids and types, and lower-case
	// in request paths.
	idSegClusters  = "Clusters"
	idSegDatabases = "Databases"
)

// clusterResource is the ARM JSON shape for Microsoft.Kusto/clusters.
type clusterResource struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	SKU        *kustoSKU         `json:"sku,omitempty"`
	Zones      []string          `json:"zones,omitempty"`
	SystemData *systemData       `json:"systemData,omitempty"`
	Properties clusterProperties `json:"properties"`
}

type clusterProperties struct {
	ProvisioningState      string `json:"provisioningState,omitempty"`
	State                  string `json:"state,omitempty"`
	URI                    string `json:"uri,omitempty"`
	DataIngestionURI       string `json:"dataIngestionUri,omitempty"`
	StateReason            string `json:"stateReason,omitempty"`
	EngineType             string `json:"engineType,omitempty"`
	PublicNetworkAccess    string `json:"publicNetworkAccess,omitempty"`
	PublicIPType           string `json:"publicIPType,omitempty"`
	RestrictOutbound       string `json:"restrictOutboundNetworkAccess,omitempty"`
	EnableStreamingIngest  *bool  `json:"enableStreamingIngest,omitempty"`
	EnableDiskEncryption   *bool  `json:"enableDiskEncryption,omitempty"`
	EnableDoubleEncryption *bool  `json:"enableDoubleEncryption,omitempty"`
	EnablePurge            *bool  `json:"enablePurge,omitempty"`
	EnableAutoStop         *bool  `json:"enableAutoStop,omitempty"`
}

type kustoSKU struct {
	Name     string `json:"name,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Capacity *int32 `json:"capacity,omitempty"`
}

type systemData struct {
	CreatedAt      *time.Time `json:"createdAt,omitempty"`
	CreatedByType  string     `json:"createdByType,omitempty"`
	LastModifiedAt *time.Time `json:"lastModifiedAt,omitempty"`
}

// databaseResource is the ARM JSON shape for .../clusters/databases. The kind
// discriminator ("ReadWrite") lets the polymorphic armkusto SDK decode it into
// a ReadWriteDatabase.
type databaseResource struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Kind       string             `json:"kind"`
	Location   string             `json:"location,omitempty"`
	Properties databaseProperties `json:"properties"`
}

type databaseProperties struct {
	SoftDeletePeriod  string `json:"softDeletePeriod,omitempty"`
	HotCachePeriod    string `json:"hotCachePeriod,omitempty"`
	ProvisioningState string `json:"provisioningState,omitempty"`
	IsFollowed        *bool  `json:"isFollowed,omitempty"`
}

// listResponse is the {value: [...]} envelope ARM uses for collection responses.
type listResponse struct {
	Value    []any  `json:"value"`
	NextLink string `json:"nextLink,omitempty"`
}

// clusterRequest is the body of a cluster PUT or PATCH.
type clusterRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	SKU        *kustoSKU         `json:"sku,omitempty"`
	Zones      []string          `json:"zones,omitempty"`
	Properties clusterProperties `json:"properties"`
}

// databaseRequest is the body of a database PUT or PATCH.
type databaseRequest struct {
	Location   string             `json:"location"`
	Properties databaseProperties `json:"properties"`
}
