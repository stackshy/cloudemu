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
			{Name: "Percentage CPU", Unit: unitPercent, PrimaryAggregation: aggAverage},
			{Name: "Network In Total", Unit: unitBytes, PrimaryAggregation: aggTotal},
			{Name: "Network Out Total", Unit: unitBytes, PrimaryAggregation: aggTotal},
			{Name: "Disk Read Bytes", Unit: unitBytes, PrimaryAggregation: aggTotal},
			{Name: "Disk Write Bytes", Unit: unitBytes, PrimaryAggregation: aggTotal},
			{Name: "Disk Read Operations/Sec", Unit: unitCountPerSecond, PrimaryAggregation: aggAverage},
			{Name: "Disk Write Operations/Sec", Unit: unitCountPerSecond, PrimaryAggregation: aggAverage},
			{Name: "Available Memory Bytes", Unit: unitBytes, PrimaryAggregation: aggAverage},
			{Name: "Available Memory Percentage", Unit: unitPercent, PrimaryAggregation: aggAverage},
		},
		"microsoft.cache/redis": {
			{Name: "connectedclients", Unit: unitCount, PrimaryAggregation: aggMaximum},
			{Name: "totalcommandsprocessed", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "cachehits", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "cachemisses", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "getcommands", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "setcommands", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "evictedkeys", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "expiredkeys", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "totalkeys", Unit: unitCount, PrimaryAggregation: aggMaximum},
			{Name: "usedmemory", Unit: unitBytes, PrimaryAggregation: aggMaximum},
			{Name: "usedmemorypercentage", Unit: unitPercent, PrimaryAggregation: aggMaximum},
			{Name: "usedmemoryRss", Unit: unitBytes, PrimaryAggregation: aggMaximum},
			{Name: "serverLoad", Unit: unitPercent, PrimaryAggregation: aggMaximum},
			{Name: "percentProcessorTime", Unit: unitPercent, PrimaryAggregation: aggMaximum},
			{Name: "cacheRead", Unit: unitBytesPerSecond, PrimaryAggregation: aggMaximum},
			{Name: "cacheWrite", Unit: unitBytesPerSecond, PrimaryAggregation: aggMaximum},
			{Name: "errors", Unit: unitCount, PrimaryAggregation: aggMaximum},
		},
		"microsoft.storage/storageaccounts": {
			{Name: "UsedCapacity", Unit: unitBytes, PrimaryAggregation: aggAverage},
			{Name: "Transactions", Unit: unitCount, PrimaryAggregation: aggTotal},
			{Name: "Ingress", Unit: unitBytes, PrimaryAggregation: aggTotal},
			{Name: "Egress", Unit: unitBytes, PrimaryAggregation: aggTotal},
			{Name: "SuccessServerLatency", Unit: unitMilliSeconds, PrimaryAggregation: aggAverage},
			{Name: "SuccessE2ELatency", Unit: unitMilliSeconds, PrimaryAggregation: aggAverage},
			{Name: metricAvailability, Unit: unitPercent, PrimaryAggregation: aggAverage},
		},
		"microsoft.keyvault/vaults": {
			{Name: "ServiceApiHit", Unit: unitCount, PrimaryAggregation: aggCount},
			{Name: "ServiceApiLatency", Unit: unitMilliSeconds, PrimaryAggregation: aggAverage},
			{Name: "ServiceApiResult", Unit: unitCount, PrimaryAggregation: aggCount},
			{Name: metricAvailability, Unit: unitPercent, PrimaryAggregation: aggAverage},
			{Name: "SaturationShoebox", Unit: unitPercent, PrimaryAggregation: aggAverage},
		},
	}
}

// ListMetricDefinitions returns the platform metrics defined for a metric
// namespace (a resource type such as Microsoft.Cache/redis), or none for one the
// catalog does not have.
func (*Mock) ListMetricDefinitions(_ context.Context, namespace string) ([]driver.MetricDefinition, error) {
	return metricCatalog()[strings.ToLower(namespace)], nil
}
