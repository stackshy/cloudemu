package monitor

import "strings"

// MetricDefinition is one platform metric Azure Monitor defines for a resource
// type, as Metric Definitions - List reports it whether or not data exists.
type MetricDefinition struct {
	Name               string
	Unit               string
	PrimaryAggregation string
}

// Units and aggregations used by the catalog.
const (
	unitPercent        = "Percent"
	unitBytes          = "Bytes"
	unitCount          = "Count"
	unitCountPerSecond = "CountPerSecond"
	unitBytesPerSecond = "BytesPerSecond"
	unitMilliSeconds   = "MilliSeconds"
	aggAverage         = "Average"
	aggTotal           = "Total"
	aggMaximum         = "Maximum"
	aggCount           = "Count"
	metricAvailability = "Availability"
)

func metricCatalog() map[string][]MetricDefinition {
	return map[string][]MetricDefinition{
		"microsoft.compute/virtualmachines": {
			{"Percentage CPU", unitPercent, aggAverage},
			{"Network In Total", unitBytes, aggTotal},
			{"Network Out Total", unitBytes, aggTotal},
			{"Disk Read Bytes", unitBytes, aggTotal},
			{"Disk Write Bytes", unitBytes, aggTotal},
			{"Disk Read Operations/Sec", unitCountPerSecond, aggAverage},
			{"Disk Write Operations/Sec", unitCountPerSecond, aggAverage},
			{"Available Memory Bytes", unitBytes, aggAverage},
			{"Available Memory Percentage", unitPercent, aggAverage},
		},
		"microsoft.cache/redis": {
			{"connectedclients", unitCount, aggMaximum},
			{"totalcommandsprocessed", unitCount, aggTotal},
			{"cachehits", unitCount, aggTotal},
			{"cachemisses", unitCount, aggTotal},
			{"getcommands", unitCount, aggTotal},
			{"setcommands", unitCount, aggTotal},
			{"evictedkeys", unitCount, aggTotal},
			{"expiredkeys", unitCount, aggTotal},
			{"totalkeys", unitCount, aggMaximum},
			{"usedmemory", unitBytes, aggMaximum},
			{"usedmemorypercentage", unitPercent, aggMaximum},
			{"usedmemoryRss", unitBytes, aggMaximum},
			{"serverLoad", unitPercent, aggMaximum},
			{"percentProcessorTime", unitPercent, aggMaximum},
			{"cacheRead", unitBytesPerSecond, aggMaximum},
			{"cacheWrite", unitBytesPerSecond, aggMaximum},
			{"errors", unitCount, aggMaximum},
		},
		"microsoft.storage/storageaccounts": {
			{"UsedCapacity", unitBytes, aggAverage},
			{"Transactions", unitCount, aggTotal},
			{"Ingress", unitBytes, aggTotal},
			{"Egress", unitBytes, aggTotal},
			{"SuccessServerLatency", unitMilliSeconds, aggAverage},
			{"SuccessE2ELatency", unitMilliSeconds, aggAverage},
			{metricAvailability, unitPercent, aggAverage},
		},
		"microsoft.keyvault/vaults": {
			{"ServiceApiHit", unitCount, aggCount},
			{"ServiceApiLatency", unitMilliSeconds, aggAverage},
			{"ServiceApiResult", unitCount, aggCount},
			{metricAvailability, unitPercent, aggAverage},
			{"SaturationShoebox", unitPercent, aggAverage},
		},
	}
}

// MetricCatalog returns the platform metrics defined for a metric namespace
// (a resource type such as Microsoft.Cache/redis), or nil for one it does not
// catalog.
func MetricCatalog(namespace string) []MetricDefinition {
	return metricCatalog()[strings.ToLower(namespace)]
}
