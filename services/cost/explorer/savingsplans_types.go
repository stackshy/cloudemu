package explorer

// Expression mirrors the Cost Explorer Expression members. GetCostAndUsage and
// GetCostForecast accept And, Or, Not, Dimensions and Tags (and reject
// CostCategories and ProductAttributes); the Savings Plans operations accept
// only AND of Dimensions.
type Expression struct {
	And               []Expression
	Or                []Expression
	Not               *Expression
	Dimensions        *DimensionFilter
	Tags              *TagFilter
	CostCategories    *struct{}
	ProductAttributes *struct{}
}

// DimensionFilter mirrors DimensionValues inside an Expression.
type DimensionFilter struct {
	Key          string
	Values       []string
	MatchOptions []string
}

// TagFilter mirrors TagValues inside an Expression.
type TagFilter struct {
	Key          string
	Values       []string
	MatchOptions []string
}

// SortDefinition mirrors SortDefinition.
type SortDefinition struct {
	Key       string
	SortOrder string
}

// SavingsPlansCoverageInput mirrors the SDK GetSavingsPlansCoverageInput.
type SavingsPlansCoverageInput struct {
	TimePeriod  *DateInterval
	Granularity string
	GroupBy     []GroupDefinition
	Filter      *Expression
	Metrics     []string
	MaxResults  *int
	NextToken   *string
	SortBy      *SortDefinition
}

type CoverageData struct {
	CoveragePercentage         string
	OnDemandCost               string
	SpendCoveredBySavingsPlans string
	TotalCost                  string
}

type SavingsPlansCoverage struct {
	Attributes map[string]string
	Coverage   CoverageData
	TimePeriod DateInterval
}

type SavingsPlansCoverageOutput struct {
	SavingsPlansCoverages []SavingsPlansCoverage
	NextToken             string
}

// SavingsPlansUtilizationInput mirrors the SDK GetSavingsPlansUtilizationInput.
type SavingsPlansUtilizationInput struct {
	TimePeriod  *DateInterval
	Granularity string
	Filter      *Expression
	SortBy      *SortDefinition
}

// SavingsPlansUtilizationDetailsInput mirrors the SDK GetSavingsPlansUtilizationDetailsInput.
type SavingsPlansUtilizationDetailsInput struct {
	TimePeriod *DateInterval
	DataType   []string
	Filter     *Expression
	MaxResults *int
	NextToken  *string
	SortBy     *SortDefinition
}

type Utilization struct {
	TotalCommitment       string
	UsedCommitment        string
	UnusedCommitment      string
	UtilizationPercentage string
}

type Savings struct {
	NetSavings             string
	OnDemandCostEquivalent string
}

type AmortizedCommitment struct {
	AmortizedRecurringCommitment string
	AmortizedUpfrontCommitment   string
	TotalAmortizedCommitment     string
}

type UtilizationByTime struct {
	TimePeriod          DateInterval
	Utilization         Utilization
	Savings             Savings
	AmortizedCommitment AmortizedCommitment
}

type UtilizationAggregates struct {
	Utilization         Utilization
	Savings             Savings
	AmortizedCommitment AmortizedCommitment
}

type SavingsPlansUtilizationOutput struct {
	Total                          UtilizationAggregates
	SavingsPlansUtilizationsByTime []UtilizationByTime
}

type SavingsPlansUtilizationDetail struct {
	SavingsPlanArn      string
	Attributes          map[string]string
	Utilization         *Utilization
	Savings             *Savings
	AmortizedCommitment *AmortizedCommitment
}

type SavingsPlansUtilizationDetailsOutput struct {
	SavingsPlansUtilizationDetails []SavingsPlansUtilizationDetail
	Total                          UtilizationAggregates
	TimePeriod                     DateInterval
	NextToken                      string
}
