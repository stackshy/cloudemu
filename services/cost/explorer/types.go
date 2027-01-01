package explorer

// Granularity values a Cost Explorer request may ask for.
const (
	granularityHourly  = "HOURLY"
	granularityDaily   = "DAILY"
	granularityMonthly = "MONTHLY"
)

// currencyUSD is the unit of every amount.
const currencyUSD = "USD"

// metricUnblended is the metric of a request that names none.
const metricUnblended = "UnblendedCost"

// hoursPerMonth is AWS's billing convention (730 h/month). The estimator yields
// a monthly figure; per-bucket amounts derive from it at this rate so HOURLY,
// DAILY and MONTHLY granularities stay mutually consistent.
const hoursPerMonth = 730.0

// costMetrics are the request metrics that carry a dollar amount. Any other
// requested metric (UsageQuantity, NormalizedUsageAmount) is a usage metric.
// The emulator does not track metered usage, so it reports zero with unit N/A.
var costMetrics = map[string]bool{ //nolint:gochecknoglobals // static lookup table
	metricUnblended:    true,
	"BlendedCost":      true,
	"AmortizedCost":    true,
	"NetUnblendedCost": true,
	"NetAmortizedCost": true,
}

// serviceDisplayNames maps a resource-discovery service token to the Cost
// Explorer SERVICE dimension display name AWS returns. Unmapped tokens fall
// through unchanged (see displayName).
var serviceDisplayNames = map[string]string{ //nolint:gochecknoglobals // static lookup table
	"compute":      "Amazon Elastic Compute Cloud - Compute",
	"storage":      "Amazon Simple Storage Service",
	"database":     "Amazon DynamoDB",
	"relationaldb": "Amazon Relational Database Service",
	"serverless":   "AWS Lambda",
	"cache":        "Amazon ElastiCache",
	"loadbalancer": "Elastic Load Balancing",
	"kubernetes":   "Amazon Elastic Container Service for Kubernetes",
	"networking":   "Amazon Virtual Private Cloud",
}

// displayName returns the Cost Explorer SERVICE display name for a
// resource-discovery service token, or the token unchanged when unmapped.
func displayName(token string) string {
	if name, ok := serviceDisplayNames[token]; ok {
		return name
	}

	return token
}

// DateInterval mirrors the Cost Explorer DateInterval (Start inclusive, End
// exclusive), as the strings the API takes.
type DateInterval struct {
	Start string
	End   string
}

// GroupDefinition mirrors the Cost Explorer GroupDefinition.
type GroupDefinition struct {
	Type string
	Key  string
}

// MetricValue mirrors the Cost Explorer MetricValue.
type MetricValue struct {
	Amount string
	Unit   string
}

// Group mirrors the Cost Explorer Group (a GroupBy bucket within a period).
type Group struct {
	Keys    []string
	Metrics map[string]MetricValue
}

// ResultByTime mirrors the Cost Explorer ResultByTime.
type ResultByTime struct {
	TimePeriod DateInterval
	Total      map[string]MetricValue
	Groups     []Group
	Estimated  bool
}

// CostAndUsageInput mirrors the members of the SDK GetCostAndUsageInput the
// explorer reads.
type CostAndUsageInput struct {
	TimePeriod  *DateInterval
	Granularity string
	Metrics     []string
	GroupBy     []GroupDefinition
	Filter      *Expression
}

// CostAndUsageOutput mirrors the members of the SDK GetCostAndUsageOutput
// the explorer fills in.
type CostAndUsageOutput struct {
	GroupDefinitions []GroupDefinition
	ResultsByTime    []ResultByTime
}

// CostForecastInput mirrors the members of the SDK GetCostForecastInput the
// explorer reads.
type CostForecastInput struct {
	TimePeriod  *DateInterval
	Metric      string
	Granularity string
	Filter      *Expression
}

// ForecastResult mirrors the Cost Explorer ForecastResult.
type ForecastResult struct {
	TimePeriod DateInterval
	MeanValue  string
}

// CostForecastOutput mirrors the SDK GetCostForecastOutput.
type CostForecastOutput struct {
	Total                 MetricValue
	ForecastResultsByTime []ForecastResult
}

// DimensionValuesInput mirrors the members of the SDK
// GetDimensionValuesInput the explorer reads.
type DimensionValuesInput struct {
	Dimension  string
	TimePeriod *DateInterval
}

// DimensionValue mirrors the Cost Explorer
// DimensionValuesWithAttributes.
type DimensionValue struct {
	Value      string
	Attributes map[string]string
}

// DimensionValuesOutput mirrors the SDK GetDimensionValuesOutput.
type DimensionValuesOutput struct {
	DimensionValues []DimensionValue
	ReturnSize      int
	TotalSize       int
}

// TagsInput mirrors the members of the SDK GetTagsInput the explorer reads.
type TagsInput struct {
	TimePeriod *DateInterval
	TagKey     *string
}

// TagsOutput mirrors the SDK GetTagsOutput.
type TagsOutput struct {
	Tags       []string
	ReturnSize int
	TotalSize  int
}
