package savingsplans

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

// Savings Plan types (SavingsPlanType enum).
const (
	planTypeCompute     = "Compute"
	planTypeEC2Instance = "EC2Instance"
	planTypeSageMaker   = "SageMaker"
)

// Payment options (SavingsPlanPaymentOption enum).
const (
	paymentAllUpfront     = "All Upfront"
	paymentPartialUpfront = "Partial Upfront"
	paymentNoUpfront      = "No Upfront"
)

// Catalog values that offerings and rates share.
const (
	serviceCodeComputeSP = "ComputeSavingsPlans"
	operationHourly      = "Hourly"
	productEC2           = "EC2"
	serviceCodeEC2       = "AmazonEC2"
	operationRun         = "RunInstances"
)

// Term durations in seconds: a one-year and a three-year commitment.
const (
	termOneYear   = int64(365 * 24 * 60 * 60)
	termThreeYear = 3 * termOneYear
)

// computeProducts are the products a Compute Savings Plan covers.
func computeProducts() []string { return []string{productEC2, "Fargate", "Lambda"} }

// seedOfferings returns a representative Savings Plans offering catalog spanning
// the Compute / EC2Instance / SageMaker plan types, both term lengths and all
// three payment options. The EC2Instance offering is scoped to region (an EC2
// Instance Savings Plan is bought per instance family per region), which is what
// its region / instanceFamily offering properties report.
func seedOfferings(region string) []driver.Offering {
	return []driver.Offering{
		{
			ID: "sp-offering-compute-1yr-no", Description: "Compute Savings Plan, 1 year, No Upfront",
			DurationSecs: termOneYear, PaymentOption: paymentNoUpfront, PlanType: planTypeCompute,
			ProductTypes: computeProducts(), ServiceCode: serviceCodeComputeSP,
			UsageType: "ComputeSP:1yrNoUpfront", Operation: operationHourly,
		},
		{
			ID: "sp-offering-compute-3yr-all", Description: "Compute Savings Plan, 3 year, All Upfront",
			DurationSecs: termThreeYear, PaymentOption: paymentAllUpfront, PlanType: planTypeCompute,
			ProductTypes: computeProducts(), ServiceCode: serviceCodeComputeSP,
			UsageType: "ComputeSP:3yrAllUpfront", Operation: operationHourly,
		},
		{
			ID: "sp-offering-ec2-1yr-partial", Description: "EC2 Instance Savings Plan, 1 year, Partial Upfront",
			DurationSecs: termOneYear, PaymentOption: paymentPartialUpfront, PlanType: planTypeEC2Instance,
			ProductTypes: []string{productEC2}, ServiceCode: serviceCodeEC2, UsageType: "EC2SP:1yrPartialUpfront",
			Operation: operationRun, EC2Family: "m5", Region: region,
		},
		{
			ID: "sp-offering-sagemaker-1yr-no", Description: "SageMaker Savings Plan, 1 year, No Upfront",
			DurationSecs: termOneYear, PaymentOption: paymentNoUpfront, PlanType: planTypeSageMaker,
			ProductTypes: []string{"SageMaker"}, ServiceCode: "AmazonSageMaker",
			UsageType: "SageMakerSP:1yrNoUpfront", Operation: "RunTrainingJob",
		},
	}
}

// findOffering returns the seeded offering with the given id.
func (s *Mock) findOffering(id string) (*driver.Offering, bool) {
	for i := range s.offerings {
		if s.offerings[i].ID == id {
			return &s.offerings[i], true
		}
	}

	return nil, false
}

// DescribeSavingsPlansOfferings returns the matching offerings, ordered by id.
func (s *Mock) DescribeSavingsPlansOfferings(_ context.Context, f *driver.OfferingFilter) ([]driver.Offering, error) {
	if err := validateOfferingFilter(f); err != nil {
		return nil, err
	}

	out := make([]driver.Offering, 0, len(s.offerings))

	for i := range s.offerings {
		if offeringMatches(f, &s.offerings[i]) {
			out = append(out, copyOffering(&s.offerings[i]))
		}
	}

	slices.SortFunc(out, func(a, b driver.Offering) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// copyOffering keeps a caller from changing the catalog.
func copyOffering(o *driver.Offering) driver.Offering {
	out := *o
	out.ProductTypes = slices.Clone(o.ProductTypes)

	return out
}
