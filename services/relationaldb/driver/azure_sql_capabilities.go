package driver

import "context"

// LocationCapability describes the Microsoft.Sql capabilities available in one
// Azure location. It mirrors the ARM locations/{location}/capabilities shape so
// clients such as the Azure SQL SDK can resolve editions, hardware families and
// capacities to service objectives.
type LocationCapability struct {
	Name                    string
	Status                  string
	Reason                  string
	SupportedServerVersions []ServerVersionCapability
}

// ServerVersionCapability is one Microsoft.Sql server version and the database
// editions it supports in a location.
type ServerVersionCapability struct {
	Name              string
	Status            string
	Reason            string
	SupportedEditions []EditionCapability
}

// EditionCapability is one Microsoft.Sql database edition and the service
// objectives it supports for a server version.
type EditionCapability struct {
	Name                            string
	Status                          string
	Reason                          string
	ZoneRedundant                   bool
	SupportedServiceLevelObjectives []ServiceObjectiveCapability
}

// ServiceObjectiveCapability is one Microsoft.Sql service objective, including
// its compute model, performance level and ARM SKU shape.
type ServiceObjectiveCapability struct {
	Name             string
	Status           string
	Reason           string
	ComputeModel     string
	PerformanceLevel PerformanceLevelCapability
	SKU              SKUCapability
	ZoneRedundant    bool
}

// PerformanceLevelCapability is a service objective's performance value and
// unit (for example 4 VCores or 50 DTU).
type PerformanceLevelCapability struct {
	Value float64
	Unit  string
}

// SKUCapability is the ARM SKU returned for a service objective. Family is
// empty for DTU objectives.
type SKUCapability struct {
	Name     string
	Tier     string
	Family   string
	Capacity int
}

// LocationCapabilities is an OPTIONAL capability for discovering the database
// editions and service objectives Microsoft.Sql offers in a location. It is
// discovered by type assertion and kept separate from RelationalDB so drivers
// without a location capability catalog are unaffected.
type LocationCapabilities interface {
	GetLocationCapabilities(ctx context.Context, location string) (*LocationCapability, error)
}
