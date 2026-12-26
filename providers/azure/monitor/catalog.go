package monitor

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var _ driver.MetricDefinitionLister = (*Mock)(nil)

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

func metricCatalog() map[string][]driver.MetricDefinition {
	return map[string][]driver.MetricDefinition{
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

// ListMetricDefinitions returns the platform metrics defined for a metric
// namespace (a resource type such as Microsoft.Cache/redis), or none for one the
// catalog does not have.
func (*Mock) ListMetricDefinitions(_ context.Context, namespace string) ([]driver.MetricDefinition, error) {
	return metricCatalog()[strings.ToLower(namespace)], nil
}
