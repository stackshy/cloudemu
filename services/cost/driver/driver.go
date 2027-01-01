// Package driver defines the interface for cost queries over the resources of a
// cloud (Azure Cost Management).
package driver

import "context"

// QueryDefinition is a cost query. Type, Timeframe and a dataset are required;
// filters are not modeled.
type QueryDefinition struct {
	// Type is ActualCost, AmortizedCost or Usage. Every type reports the same
	// estimate.
	Type string
	// Timeframe is MonthToDate, BillingMonthToDate, TheLastMonth,
	// TheLastBillingMonth, WeekToDate or Custom, which reads From and To.
	Timeframe string
	// From and To bound a Custom timeframe, as RFC 3339 times or yyyy-mm-dd.
	From string
	To   string
	// DatasetPresent reports whether the request carried a dataset object. Any
	// Granularity, Aggregation or Grouping also implies a dataset; the flag
	// distinguishes an explicit empty dataset from an omitted one.
	DatasetPresent bool
	// Granularity is Daily, Monthly or None (also when empty).
	Granularity string
	// Aggregation is keyed by alias.
	Aggregation map[string]Aggregation
	Grouping    []Grouping
}

// Aggregation is one aggregated column of a query.
type Aggregation struct {
	Name     string
	Function string
}

// Grouping is one dimension or tag a query groups by. Type is Dimension (the
// default when empty) or TagKey (also accepted as Tag); Name is the dimension
// name, such as ServiceName, ResourceType, ResourceGroupName or
// ResourceLocation, or the tag key for a tag grouping.
type Grouping struct {
	Type string
	Name string
}

// Column describes one column of a result. Type is Number, String or Datetime.
type Column struct {
	Name string
	Type string
}

// QueryResult is the table a query answers: the cost columns first, then one
// column per grouping, the date of a granular query, and the currency.
type QueryResult struct {
	Columns []Column
	Rows    [][]any
}

// CostManagement answers cost queries.
//
//cloudemu:primary
type CostManagement interface {
	// QueryUsage prices the resources that exist. scope is the ARM id the query
	// is sent to: a subscription, resource group, management group or billing
	// scope. Every scope reports all resources.
	QueryUsage(ctx context.Context, scope string, def *QueryDefinition) (*QueryResult, error)
}
