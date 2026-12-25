package cloudbilling

// Seeded identifiers. The billing-account id follows GCP's
// XXXXXX-XXXXXX-XXXXXX shape; the service ids mirror real Cloud Billing
// catalog ids for Compute Engine and Cloud Storage.
const (
	SeedAccountID    = "012345-567890-ABCDEF"
	computeServiceID = "6F81-5844-456A"
	storageServiceID = "95FF-2EF5-5EA1"

	usd            = "USD"
	gcpBusinessKey = "businessEntities/GCP"

	// Seeded USD unit prices, in nano-units per usage unit (1 unit = 1 USD).
	computeCoreHourNanos = 21181818 // ~$0.0212 per vCPU-hour
	storageGiBMonthNanos = 20000000 // $0.020 per GiB-month
)

// seedAccount is the open billing account every new backend starts with.
func seedAccount() *BillingAccount {
	return &BillingAccount{
		Name:         AccountsPrefix + SeedAccountID,
		Open:         true,
		DisplayName:  "CloudEmu Billing Account",
		CurrencyCode: usd,
	}
}

// Services returns the static service catalog.
func Services() []*Service {
	return []*Service{
		{
			Name:               "services/" + computeServiceID,
			ServiceID:          computeServiceID,
			DisplayName:        "Compute Engine",
			BusinessEntityName: gcpBusinessKey,
		},
		{
			Name:               "services/" + storageServiceID,
			ServiceID:          storageServiceID,
			DisplayName:        "Cloud Storage",
			BusinessEntityName: gcpBusinessKey,
		},
	}
}

// SKUs returns the static SKUs of a catalog service; ok is false for a
// service the catalog does not hold.
func SKUs(serviceID string) (skus []*SKU, ok bool) {
	switch serviceID {
	case computeServiceID:
		return []*SKU{newSKU(computeServiceID, "D041-B8A1-6E0B", "N1 Predefined Instance Core running in Americas",
			"h", "hour", 0, computeCoreHourNanos)}, true
	case storageServiceID:
		return []*SKU{newSKU(storageServiceID, "E5F0-6A5D-7BAD", "Standard Storage US Regional",
			"GiBy.mo", "gibibyte month", 0, storageGiBMonthNanos)}, true
	default:
		return nil, false
	}
}

// newSKU builds a seeded SKU priced at units + nanos per usage unit in USD.
func newSKU(serviceID, skuID, desc, usageUnit, usageUnitDesc string, units, nanos int64) *SKU {
	return &SKU{
		Name:                "services/" + serviceID + "/skus/" + skuID,
		SkuID:               skuID,
		Description:         desc,
		ServiceProviderName: "Google",
		ServiceRegions:      []string{"us-central1"},
		PricingInfo: []PricingInfo{{
			Summary:                "",
			CurrencyConversionRate: 1,
			PricingExpression: &PricingExpression{
				UsageUnit:            usageUnit,
				UsageUnitDescription: usageUnitDesc,
				BaseUnit:             usageUnit,
				DisplayQuantity:      1,
				TieredRates: []TieredRate{{
					StartUsageAmount: 0,
					UnitPrice:        &Money{CurrencyCode: usd, Units: units, Nanos: nanos},
				}},
			},
		}},
	}
}
