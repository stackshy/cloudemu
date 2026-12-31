package costexplorer

import "github.com/stackshy/cloudemu/v2/services/cost/explorer"

// The requests and most answers have the field names of the API, so they are
// encoded as they are. The types here leave out the members that are not set.

// same writes an answer as it is.
func same[T any](out *T) any { return out }

type costAndUsageOutput struct {
	GroupDefinitions []explorer.GroupDefinition `json:"GroupDefinitions,omitempty"`
	ResultsByTime    []explorer.ResultByTime    `json:"ResultsByTime"`
}

func costAndUsageBody(out *explorer.CostAndUsageOutput) any { return costAndUsageOutput(*out) }

type dimensionValue struct {
	Value      string            `json:"Value"`
	Attributes map[string]string `json:"Attributes,omitempty"`
}

type dimensionValuesOutput struct {
	DimensionValues []dimensionValue `json:"DimensionValues"`
	ReturnSize      int              `json:"ReturnSize"`
	TotalSize       int              `json:"TotalSize"`
}

func dimensionValuesBody(out *explorer.DimensionValuesOutput) any {
	values := make([]dimensionValue, 0, len(out.DimensionValues))
	for _, v := range out.DimensionValues {
		values = append(values, dimensionValue(v))
	}

	return dimensionValuesOutput{DimensionValues: values, ReturnSize: out.ReturnSize, TotalSize: out.TotalSize}
}

type savingsPlansCoverageOutput struct {
	SavingsPlansCoverages []explorer.SavingsPlansCoverage `json:"SavingsPlansCoverages"`
	NextToken             string                          `json:"NextToken,omitempty"`
}

func coverageBody(out *explorer.SavingsPlansCoverageOutput) any {
	return savingsPlansCoverageOutput(*out)
}

type savingsPlansUtilizationDetail struct {
	SavingsPlanArn      string                        `json:"SavingsPlanArn"`
	Attributes          map[string]string             `json:"Attributes,omitempty"`
	Utilization         *explorer.Utilization         `json:"Utilization,omitempty"`
	Savings             *explorer.Savings             `json:"Savings,omitempty"`
	AmortizedCommitment *explorer.AmortizedCommitment `json:"AmortizedCommitment,omitempty"`
}

type savingsPlansUtilizationDetailsOutput struct {
	SavingsPlansUtilizationDetails []savingsPlansUtilizationDetail `json:"SavingsPlansUtilizationDetails"`
	Total                          explorer.UtilizationAggregates  `json:"Total"`
	TimePeriod                     explorer.DateInterval           `json:"TimePeriod"`
	NextToken                      string                          `json:"NextToken,omitempty"`
}

func detailsBody(out *explorer.SavingsPlansUtilizationDetailsOutput) any {
	details := make([]savingsPlansUtilizationDetail, 0, len(out.SavingsPlansUtilizationDetails))
	for i := range out.SavingsPlansUtilizationDetails {
		details = append(details, savingsPlansUtilizationDetail(out.SavingsPlansUtilizationDetails[i]))
	}

	return savingsPlansUtilizationDetailsOutput{
		SavingsPlansUtilizationDetails: details, Total: out.Total, TimePeriod: out.TimePeriod, NextToken: out.NextToken,
	}
}
