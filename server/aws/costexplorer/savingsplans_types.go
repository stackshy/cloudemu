package costexplorer

// expression mirrors the Cost Explorer Expression members.
type expression struct {
	And               []expression    `json:"And"`
	Or                []expression    `json:"Or"`
	Not               *expression     `json:"Not"`
	Dimensions        *dimensionValue `json:"Dimensions"`
	Tags              *tagValues      `json:"Tags"`
	CostCategories    *struct{}       `json:"CostCategories"`
	ProductAttributes *struct{}       `json:"ProductAttributes"`
}

// tagValues mirrors TagValues inside an Expression.
type tagValues struct {
	Key          string   `json:"Key"`
	Values       []string `json:"Values"`
	MatchOptions []string `json:"MatchOptions"`
}

// dimensionValue mirrors DimensionValues inside an Expression.
type dimensionValue struct {
	Key          string   `json:"Key"`
	Values       []string `json:"Values"`
	MatchOptions []string `json:"MatchOptions"`
}

// sortDefinition mirrors SortDefinition.
type sortDefinition struct {
	Key       string `json:"Key"`
	SortOrder string `json:"SortOrder"`
}

// spCoverageInput mirrors the SDK GetSavingsPlansCoverageInput.
type spCoverageInput struct {
	TimePeriod  *dateInterval     `json:"TimePeriod"`
	Granularity string            `json:"Granularity"`
	GroupBy     []groupDefinition `json:"GroupBy"`
	Filter      *expression       `json:"Filter"`
	Metrics     []string          `json:"Metrics"`
	MaxResults  *int              `json:"MaxResults"`
	NextToken   *string           `json:"NextToken"`
	SortBy      *sortDefinition   `json:"SortBy"`
}

type spCoverageData struct {
	CoveragePercentage         string `json:"CoveragePercentage"`
	OnDemandCost               string `json:"OnDemandCost"`
	SpendCoveredBySavingsPlans string `json:"SpendCoveredBySavingsPlans"`
	TotalCost                  string `json:"TotalCost"`
}

type spCoverage struct {
	Attributes map[string]string `json:"Attributes"`
	Coverage   spCoverageData    `json:"Coverage"`
	TimePeriod dateInterval      `json:"TimePeriod"`
}

type spCoverageOutput struct {
	SavingsPlansCoverages []spCoverage `json:"SavingsPlansCoverages"`
	NextToken             string       `json:"NextToken,omitempty"`
}

// spUtilizationInput mirrors the SDK GetSavingsPlansUtilizationInput.
type spUtilizationInput struct {
	TimePeriod  *dateInterval   `json:"TimePeriod"`
	Granularity string          `json:"Granularity"`
	Filter      *expression     `json:"Filter"`
	SortBy      *sortDefinition `json:"SortBy"`
}

// spDetailsInput mirrors the SDK GetSavingsPlansUtilizationDetailsInput.
type spDetailsInput struct {
	TimePeriod *dateInterval   `json:"TimePeriod"`
	DataType   []string        `json:"DataType"`
	Filter     *expression     `json:"Filter"`
	MaxResults *int            `json:"MaxResults"`
	NextToken  *string         `json:"NextToken"`
	SortBy     *sortDefinition `json:"SortBy"`
}

type spUtilization struct {
	TotalCommitment       string `json:"TotalCommitment"`
	UsedCommitment        string `json:"UsedCommitment"`
	UnusedCommitment      string `json:"UnusedCommitment"`
	UtilizationPercentage string `json:"UtilizationPercentage"`
}

type spSavings struct {
	NetSavings             string `json:"NetSavings"`
	OnDemandCostEquivalent string `json:"OnDemandCostEquivalent"`
}

type spAmortized struct {
	AmortizedRecurringCommitment string `json:"AmortizedRecurringCommitment"`
	AmortizedUpfrontCommitment   string `json:"AmortizedUpfrontCommitment"`
	TotalAmortizedCommitment     string `json:"TotalAmortizedCommitment"`
}

type spUtilizationByTime struct {
	TimePeriod          dateInterval  `json:"TimePeriod"`
	Utilization         spUtilization `json:"Utilization"`
	Savings             spSavings     `json:"Savings"`
	AmortizedCommitment spAmortized   `json:"AmortizedCommitment"`
}

type spAggregates struct {
	Utilization         spUtilization `json:"Utilization"`
	Savings             spSavings     `json:"Savings"`
	AmortizedCommitment spAmortized   `json:"AmortizedCommitment"`
}

type spUtilizationOutput struct {
	Total                          spAggregates          `json:"Total"`
	SavingsPlansUtilizationsByTime []spUtilizationByTime `json:"SavingsPlansUtilizationsByTime"`
}

type spDetail struct {
	SavingsPlanArn      string            `json:"SavingsPlanArn"`
	Attributes          map[string]string `json:"Attributes,omitempty"`
	Utilization         *spUtilization    `json:"Utilization,omitempty"`
	Savings             *spSavings        `json:"Savings,omitempty"`
	AmortizedCommitment *spAmortized      `json:"AmortizedCommitment,omitempty"`
}

type spDetailsOutput struct {
	SavingsPlansUtilizationDetails []spDetail   `json:"SavingsPlansUtilizationDetails"`
	Total                          spAggregates `json:"Total"`
	TimePeriod                     dateInterval `json:"TimePeriod"`
	NextToken                      string       `json:"NextToken,omitempty"`
}
