package pricing

import "strings"

// The rates below are the pay-as-you-go US dollar prices of Oracle's official
// price list, which are the same in every commercial region. Each row links
// the entry of its part number. Always Free allowances are not subtracted.

// ociShapeRate prices one compute shape series.
type ociShapeRate struct {
	ocpuHour float64 // per OCPU and hour
	gbHour   float64 // per GB of memory and hour; zero when the OCPU includes it
}

// ociShapeHourly is keyed by shape series: the shape name without its VM or BM
// prefix and its size.
//
//nolint:gochecknoglobals // static pricing table
var ociShapeHourly = map[string]ociShapeRate{
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B93113&currencyCode=USD (memory: B93114)
	"Standard.E4": {ocpuHour: 0.025, gbHour: 0.0015},
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B97384&currencyCode=USD (memory: B97385)
	"Standard.E5": {ocpuHour: 0.03, gbHour: 0.002},
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B93297&currencyCode=USD (memory: B93298)
	"Standard.A1": {ocpuHour: 0.01, gbHour: 0.0015},
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B94176&currencyCode=USD (memory: B94177)
	"Standard3": {ocpuHour: 0.04, gbHour: 0.0015},
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B93311&currencyCode=USD (memory: B93312)
	"Optimized3": {ocpuHour: 0.054, gbHour: 0.0015},
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B88514&currencyCode=USD
	"Standard2": {ocpuHour: 0.0638},
}

// ociLoadBalancerKey is the load balancer row of networkingHourly.
const ociLoadBalancerKey = "oci:load-balancer"

const (
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B91961&currencyCode=USD
	ociBlockGBMonth = 0.0255
	// Per volume performance unit and GB:
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B91962&currencyCode=USD
	ociBlockVPUGBMonth = 0.0017
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B93030&currencyCode=USD
	ociLoadBalancerHourly = 0.0113
	// Per ECPU of a MySQL shape:
	// https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B108030&currencyCode=USD
	ociMySQLECPUHourly = 0.0366
)

// ociInstanceHourly prices an instance by its OCPUs and memory, or at the
// default rate when its shape series or size is unknown.
func ociInstanceHourly(shape string, props map[string]any) float64 {
	rate, ok := ociShapeHourly[ociShapeSeries(shape)]
	ocpus := number(props["ocpus"])

	if !ok || ocpus == 0 {
		return defaultComputeHourly
	}

	return rate.ocpuHour*ocpus + rate.gbHour*number(props["memoryInGBs"])
}

// ociShapeSeries maps "VM.Standard.E4.Flex" to "Standard.E4" and
// "VM.Standard2.1" to "Standard2".
func ociShapeSeries(shape string) string {
	_, series, _ := strings.Cut(shape, ".")

	if i := strings.LastIndexByte(series, '.'); i >= 0 {
		return series[:i]
	}

	return series
}

// ociVolumeGBMonth is the price per GB of a block volume, which grows with its
// performance units.
func ociVolumeGBMonth(props map[string]any) float64 {
	return ociBlockGBMonth + ociBlockVPUGBMonth*number(props["diskIOPSReadWrite"])
}
