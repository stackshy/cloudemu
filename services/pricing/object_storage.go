package pricing

import (
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// bytesPerGB is a gigabyte as the four clouds bill storage: 2^30 bytes.
const bytesPerGB = 1 << 30

// Sources of the object storage rates. Requests, retrieval, minimum storage
// durations and volume discounts are not priced, and free allowances are not
// subtracted.
const (
	// AWS, "US East (N. Virginia)", first tier. The page's data is
	// https://b0.p.awsstatic.com/pricing/2.0/meteredUnitMaps/s3/USD/current/s3.json
	srcS3 = "https://aws.amazon.com/s3/pricing/"
	// Azure, eastus, General Block Blob v2 "Data Stored", first tier.
	srcBlob = "https://azure.microsoft.com/en-us/pricing/details/storage/blobs/"
	// Google, Iowa (us-central1), or the US, EU and Asia multi-regions.
	srcGCS = "https://cloud.google.com/storage/pricing"
	// Oracle, by part number.
	srcOCIStandard = "https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B91628&currencyCode=USD"
	srcOCIInfreq   = "https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B93000&currencyCode=USD"
	srcOCIArchive  = "https://apexapps.oracle.com/pls/apex/cetools/api/v1/products/?partNumber=B91633&currencyCode=USD"
)

// classStandard is the default storage class of S3 and GCS.
const classStandard = "STANDARD"

// objectRate is the price of a stored GB for a month and the official price
// list it comes from.
type objectRate struct {
	usd    float64
	source string
}

// objectGBMonth is keyed "provider:class", for Azure
// "azure:tier:redundancy" and for a GCS multi-region "gcp:class:multi".
//
//nolint:gochecknoglobals // static pricing table
var objectGBMonth = map[string]objectRate{
	"aws:STANDARD":            {0.023, srcS3},
	"aws:STANDARD_IA":         {0.0125, srcS3},
	"aws:ONEZONE_IA":          {0.01, srcS3},
	"aws:INTELLIGENT_TIERING": {0.023, srcS3}, // the frequent access tier
	"aws:GLACIER_IR":          {0.004, srcS3},
	"aws:GLACIER":             {0.0036, srcS3},
	"aws:DEEP_ARCHIVE":        {0.00099, srcS3},
	"aws:REDUCED_REDUNDANCY":  {0.024, srcS3},
	"aws:EXPRESS_ONEZONE":     {0.11, srcS3},

	"azure:Hot:LRS":       {0.0208, srcBlob},
	"azure:Hot:ZRS":       {0.026, srcBlob},
	"azure:Hot:GRS":       {0.0458, srcBlob},
	"azure:Hot:RAGRS":     {0.0589, srcBlob},
	"azure:Hot:GZRS":      {0.0468, srcBlob},
	"azure:Hot:RAGZRS":    {0.0585, srcBlob},
	"azure:Cool:LRS":      {0.0152, srcBlob},
	"azure:Cool:ZRS":      {0.019, srcBlob},
	"azure:Cool:GRS":      {0.0334, srcBlob},
	"azure:Cool:RAGRS":    {0.0425, srcBlob},
	"azure:Cool:GZRS":     {0.0342, srcBlob},
	"azure:Cool:RAGZRS":   {0.04275, srcBlob},
	"azure:Cold:LRS":      {0.0036, srcBlob},
	"azure:Cold:ZRS":      {0.004, srcBlob},
	"azure:Cold:GRS":      {0.0081, srcBlob},
	"azure:Cold:RAGRS":    {0.0101, srcBlob},
	"azure:Cold:GZRS":     {0.0085, srcBlob},
	"azure:Cold:RAGZRS":   {0.0106, srcBlob},
	"azure:Archive:LRS":   {0.00099, srcBlob},
	"azure:Archive:GRS":   {0.00299, srcBlob},
	"azure:Archive:RAGRS": {0.00299, srcBlob},
	"azure:Premium:LRS":   {0.15, srcBlob},
	"azure:Premium:ZRS":   {0.2, srcBlob},

	"gcp:STANDARD":       {0.02, srcGCS},
	"gcp:NEARLINE":       {0.01, srcGCS},
	"gcp:COLDLINE":       {0.004, srcGCS},
	"gcp:ARCHIVE":        {0.0012, srcGCS},
	"gcp:STANDARD:multi": {0.026, srcGCS},
	"gcp:NEARLINE:multi": {0.015, srcGCS},
	"gcp:COLDLINE:multi": {0.00875, srcGCS},
	"gcp:ARCHIVE:multi":  {0.003, srcGCS},

	"oci:Standard":         {0.0255, srcOCIStandard},
	"oci:InfrequentAccess": {0.01, srcOCIInfreq},
	"oci:Archive":          {0.0026, srcOCIArchive},
}

// defaultObjectClass is the class a provider stores an object in when nothing
// chooses one. It also prices a class the table does not list.
//
//nolint:gochecknoglobals // static pricing table
var defaultObjectClass = map[string]string{
	provAWS: classStandard, provAzure: "Hot", provGCP: classStandard, provOCI: "Standard",
}

// MonthlyResource is Monthly for a discovered resource. A bucket costs what it
// stores in each storage class.
func MonthlyResource(r *resourcediscovery.Resource) float64 {
	if len(r.StoredBytes) == 0 {
		return Monthly(r.Provider, r.Service, r.Type, r.SKU, r.Region, r.Properties)
	}

	total := 0.0

	for _, class := range slices.Sorted(maps.Keys(r.StoredBytes)) {
		total += Monthly(r.Provider, r.Service, r.Type, r.SKU, r.Region,
			map[string]any{propSizeBytes: r.StoredBytes[class], propStorageClass: class})
	}

	return total
}

// The Monthly properties of a bucket: the bytes stored in one storage class.
const (
	propSizeBytes    = "sizeBytes"
	propStorageClass = "storageClass"
)

// bucketMonthly prices the bytes a bucket stores in one storage class.
func bucketMonthly(provider, sku, region string, props map[string]any) float64 {
	class, _ := props[propStorageClass].(string)

	rate, ok := objectGBMonth[objectRateKey(provider, class, sku, region)]
	if !ok {
		rate = objectGBMonth[objectRateKey(provider, defaultObjectClass[provider], sku, region)]
	}

	return rate.usd * number(props[propSizeBytes]) / bytesPerGB
}

func objectRateKey(provider, class, sku, region string) string {
	key := provider + ":" + class

	switch provider {
	case provAzure:
		return key + ":" + azureRedundancy(sku)
	case provGCP:
		switch strings.ToUpper(region) {
		case "US", "EU", "ASIA":
			return key + ":multi"
		}
	}

	return key
}

// azureRedundancy is the redundancy of a storage account SKU: "GRS" for
// Standard_GRS, and LRS when there is no SKU.
func azureRedundancy(sku string) string {
	if _, redundancy, ok := strings.Cut(sku, "_"); ok {
		return redundancy
	}

	return "LRS"
}
