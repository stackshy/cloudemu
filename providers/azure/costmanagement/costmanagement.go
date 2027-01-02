// Package costmanagement answers Azure Cost Management queries. It prices the
// resources that exist through services/cost and services/pricing, so the same
// resources always cost the same. It holds no state.
package costmanagement

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/cost/driver"
	"github.com/stackshy/cloudemu/v2/services/pricing"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// currency is the single currency the emulator prices in; services/pricing
// returns USD figures.
const currency = "USD"

// defaultCostColumn is the name of the cost column when a request omits its
// aggregation (or an aggregation omits its column name).
const defaultCostColumn = "Cost"

// Column types.
const (
	typeNumber = "Number"
	typeString = "String"
)

// keySep separates the per-dimension values of a composite grouping key. It is
// a control byte that cannot occur in any dimension value.
const keySep = "\x00"

// trailingSlots is the capacity headroom a column/row slice reserves for the
// two trailing entries every layout may carry: the optional granularity date
// column and the always-present Currency column.
const trailingSlots = 2

// tagKeyColumns is the number of columns a TagKey grouping expands to.
const tagKeyColumns = 2

// Granularity tokens the request may carry (lower-cased on read).
const (
	granularityDaily   = "daily"
	granularityMonthly = "monthly"
)

// Query type and timeframe values Azure defines for a Cost Management query.
//
//nolint:gochecknoglobals // static lookup table
var queryTypes = []string{"ActualCost", "AmortizedCost", "Usage"}

//nolint:gochecknoglobals // static lookup table
var queryTimeframes = []string{
	"BillingMonthToDate", "Custom", "MonthToDate", "TheLastBillingMonth", "TheLastMonth", "WeekToDate",
}

// hoursPerDay pro-rates a monthly estimate down to one day together with
// pricing.HoursPerMonth (the shared 730-hours-per-month convention AWS Cost
// Explorer's perBucketRate also uses), so a Daily query's per-day rows sum to
// ~= the monthly figure both FinOps surfaces report and the two can't drift.
const hoursPerDay = 24.0

var _ driver.CostManagement = (*Mock)(nil)

// Mock prices an inventory.
type Mock struct {
	inv   cost.Inventory
	clock config.Clock
}

// New returns a mock over inv, the resource discovery engine of the provider.
// The clock dates the timeframe of a query.
func New(inv cost.Inventory, clock config.Clock) *Mock {
	return &Mock{inv: inv, clock: clock}
}

// QueryUsage prices the resources and shapes them into the columns and rows of
// the query. It refuses a query without type, timeframe or dataset, or with a
// type or timeframe Azure does not define. The estimate is not split by scope.
// See https://learn.microsoft.com/en-us/rest/api/cost-management/query/usage.
func (m *Mock) QueryUsage(ctx context.Context, _ string, def *driver.QueryDefinition) (*driver.QueryResult, error) {
	if err := validateQuery(def); err != nil {
		return nil, err
	}

	lines, _, err := cost.Estimate(ctx, m.inv)
	if err != nil {
		return nil, err
	}

	columns, rows := shape(def, lines, m.clock.Now().UTC())

	return &driver.QueryResult{Columns: columns, Rows: rows}, nil
}

// validateQuery refuses a query Azure does not accept: type, timeframe and
// dataset are required, and type and timeframe must name values Azure defines.
func validateQuery(def *driver.QueryDefinition) error {
	if def == nil {
		return cerrors.New(cerrors.InvalidArgument, "query definition is required")
	}

	if err := validateQueryValue("type", def.Type, queryTypes); err != nil {
		return err
	}

	if err := validateQueryValue("timeframe", def.Timeframe, queryTimeframes); err != nil {
		return err
	}

	if !hasQueryDataset(def) {
		return cerrors.New(cerrors.InvalidArgument, "dataset is required")
	}

	return nil
}

// hasQueryDataset reports whether def names a dataset, either through an
// explicit dataset object or through one of the fields a dataset carries.
func hasQueryDataset(def *driver.QueryDefinition) bool {
	return def.DatasetPresent || def.Granularity != "" || len(def.Aggregation) > 0 || len(def.Grouping) > 0
}

// validateQueryValue checks value against allowed, ignoring case, and refuses an
// empty or unknown value.
func validateQueryValue(field, value string, allowed []string) error {
	if value == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s is required", field)
	}

	for _, v := range allowed {
		if strings.EqualFold(value, v) {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"The value '%s' of parameter '%s' is not valid. Supported values: %s.",
		value, field, strings.Join(allowed, ", "))
}

// shape turns the priced cost lines into the Cost Management columns/rows for
// the requested granularity and grouping. Column order follows the real API:
// the cost aggregation column(s) first, then one column per grouping dimension,
// then the granularity date column (if any), then Currency last; every row is
// ordered to match.
//
// Granularity drives how the estate's monthly cost is spread over the query's
// time period, mirroring AWS Cost Explorer: Daily emits one row (per group) per
// day in the period, each pro-rated to a per-day rate; Monthly emits one row per
// group at the full monthly figure; an absent/None granularity emits a single
// aggregate over the period. now dates the timeframe.
func shape(def *driver.QueryDefinition, lines []cost.Line, now time.Time) (columns []driver.Column, rows [][]any) {
	costCols := costColumnNames(def)
	groups := groupings(def)
	gran := strings.ToLower(def.Granularity)

	dateCol, hasDate := granularityColumn(gran)
	columns = buildColumns(costCols, dateCol, hasDate, groups)

	switch gran {
	case granularityDaily:
		rows = dailyRows(def, costCols, groups, lines, now)
	case granularityMonthly:
		rows = bucketRows(costCols, groups, lines, monthlyDateValue(now), true, 1.0)
	default:
		rows = bucketRows(costCols, groups, lines, nil, false, 1.0)
	}

	return columns, rows
}

// buildColumns assembles the column descriptors in wire order. A TagKey
// grouping expands to the fixed TagKey and TagValue columns.
func buildColumns(costCols []string, dateCol driver.Column, hasDate bool, groups []grouping) []driver.Column {
	columns := make([]driver.Column, 0, len(costCols)+tagKeyColumns*len(groups)+trailingSlots)

	for _, name := range costCols {
		columns = append(columns, driver.Column{Name: name, Type: typeNumber})
	}

	for _, g := range groups {
		if isTagKeyGrouping(g) {
			columns = append(columns,
				driver.Column{Name: "TagKey", Type: typeString},
				driver.Column{Name: "TagValue", Type: typeString},
			)

			continue
		}

		columns = append(columns, driver.Column{Name: g.name, Type: typeString})
	}

	if hasDate {
		columns = append(columns, dateCol)
	}

	return append(columns, driver.Column{Name: "Currency", Type: typeString})
}

// dailyRows spreads the estate over each day in the query's time period, one row
// (per group) per day carrying the per-day pro-rated cost stamped with that
// day's yyyymmdd UsageDate. An empty estate yields no rows, matching the
// aggregate path.
func dailyRows(def *driver.QueryDefinition, costCols []string, groups []grouping, lines []cost.Line, now time.Time) [][]any {
	if len(lines) == 0 {
		return [][]any{}
	}

	start, end := queryDateRange(def, now)
	scale := hoursPerDay / float64(pricing.HoursPerMonth)

	var rows [][]any

	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		ymd := d.Year()*10000 + int(d.Month())*100 + d.Day()
		rows = append(rows, bucketRows(costCols, groups, lines, ymd, true, scale)...)
	}

	return rows
}

// bucketRows shapes the rows for a single time bucket (a day, a month, or the
// whole period), scaling each cost by scale and stamping the given date value.
// It dispatches to the ungrouped aggregate or the grouped-by-dimension layout.
func bucketRows(costCols []string, groups []grouping, lines []cost.Line, dateVal any, hasDate bool, scale float64) [][]any {
	if len(groups) == 0 {
		return ungroupedRows(costCols, lines, dateVal, hasDate, scale)
	}

	return groupedRows(costCols, groups, lines, dateVal, hasDate, scale)
}

// ungroupedRows returns the single aggregate row (or none, when the estate is
// empty) for a query with no grouping dimensions, scaled to the bucket rate.
func ungroupedRows(costCols []string, lines []cost.Line, dateVal any, hasDate bool, scale float64) [][]any {
	if len(lines) == 0 {
		return [][]any{}
	}

	var total float64
	for i := range lines {
		total += lines[i].MonthlyUSD
	}

	return [][]any{buildRow(costCols, total*scale, dateVal, hasDate, nil)}
}

// groupedRows buckets the lines by the composite grouping key and returns one
// row per bucket, scaled to the bucket rate, sorted for deterministic output.
func groupedRows(costCols []string, groups []grouping, lines []cost.Line, dateVal any, hasDate bool, scale float64) [][]any {
	type bucket struct {
		dims  []any
		total float64
	}

	buckets := map[string]*bucket{}

	for i := range lines {
		dims := make([]any, 0, tagKeyColumns*len(groups))
		for _, g := range groups {
			dims = append(dims, groupValues(g, &lines[i])...)
		}

		key := groupingKey(dims)
		if b := buckets[key]; b != nil {
			b.total += lines[i].MonthlyUSD
		} else {
			buckets[key] = &bucket{dims: dims, total: lines[i].MonthlyUSD}
		}
	}

	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	rows := make([][]any, 0, len(keys))

	for _, k := range keys {
		b := buckets[k]
		rows = append(rows, buildRow(costCols, b.total*scale, dateVal, hasDate, b.dims))
	}

	return rows
}

// buildRow lays out one row: the cost value repeated for each cost column, the
// grouping dimension values, the date value (if the query is granular), and the
// currency last, matching buildColumns.
func buildRow(costCols []string, total, dateVal any, hasDate bool, dims []any) []any {
	row := make([]any, 0, len(costCols)+len(dims)+trailingSlots)

	for range costCols {
		row = append(row, total)
	}

	row = append(row, dims...)

	if hasDate {
		row = append(row, dateVal)
	}

	return append(row, currency)
}

// costColumnNames resolves the response column name(s) for the cost
// aggregation. Real Cost Management names each cost column after the
// aggregation's own column name (e.g. {name:"PreTaxCost"} -> "PreTaxCost"), not
// the dictionary alias; aliases are sorted so the order is deterministic. A
// request with no aggregation gets a single default "Cost" column.
func costColumnNames(def *driver.QueryDefinition) []string {
	aggs := def.Aggregation
	if len(aggs) == 0 {
		return []string{defaultCostColumn}
	}

	aliases := make([]string, 0, len(aggs))
	for alias := range aggs {
		aliases = append(aliases, alias)
	}

	sort.Strings(aliases)

	names := make([]string, 0, len(aliases))

	for _, alias := range aliases {
		name := aggs[alias].Name
		if name == "" {
			name = defaultCostColumn
		}

		names = append(names, name)
	}

	return names
}

// grouping is one requested grouping column: the dimension or tag key name and
// the grouping type that decides how to read its value from a cost line.
type grouping struct {
	kind string
	name string
}

// groupings returns the requested grouping columns in order, dropping entries
// without a name.
func groupings(def *driver.QueryDefinition) []grouping {
	if len(def.Grouping) == 0 {
		return nil
	}

	groups := make([]grouping, 0, len(def.Grouping))

	for _, g := range def.Grouping {
		if g.Name != "" {
			groups = append(groups, grouping{kind: g.Type, name: g.Name})
		}
	}

	return groups
}

// granularityColumn returns the date column for a granularity and whether the
// query is granular at all. Daily buckets carry a numeric yyyymmdd UsageDate (as
// real Cost Management does); Monthly carries a BillingMonth timestamp.
// "None"/absent granularity has no date column: a single aggregate over the
// period.
func granularityColumn(gran string) (driver.Column, bool) {
	switch gran {
	case granularityDaily:
		return driver.Column{Name: "UsageDate", Type: typeNumber}, true
	case granularityMonthly:
		return driver.Column{Name: "BillingMonth", Type: "Datetime"}, true
	default:
		return driver.Column{}, false
	}
}

// monthlyDateValue is the BillingMonth value for a Monthly query: the first of
// now's month, in the timestamp form real Cost Management emits.
func monthlyDateValue(now time.Time) any {
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	return month.Format("2006-01-02T15:04:05")
}

// queryDateRange resolves the inclusive [start, end] day range a granular query
// spans from its timeframe. MonthToDate, BillingMonthToDate and WeekToDate (the
// emulator approximates the latter two as month-to-date) run from the first of
// the current month to today; TheLastMonth and TheLastBillingMonth span the
// whole previous calendar month; Custom uses the request's explicit time period.
// A malformed Custom period falls back to month-to-date, so a granular query
// always yields at least one day. now is the query time.
func queryDateRange(def *driver.QueryDefinition, now time.Time) (start, end time.Time) {
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	switch strings.ToLower(def.Timeframe) {
	case "custom":
		if from, to, ok := customRange(def.From, def.To); ok {
			return from, to
		}
	case "thelastmonth", "thelastbillingmonth":
		lastEnd := monthStart.AddDate(0, 0, -1)
		lastStart := time.Date(lastEnd.Year(), lastEnd.Month(), 1, 0, 0, 0, 0, time.UTC)

		return lastStart, lastEnd
	}

	return monthStart, truncateDay(now)
}

// customRange resolves a Custom timeframe's explicit [from, to] day range,
// reporting ok=false when the period is absent, unparsable, or inverted.
func customRange(fromDate, toDate string) (start, end time.Time, ok bool) {
	from, okFrom := parseCMDate(fromDate)
	to, okTo := parseCMDate(toDate)

	if !okFrom || !okTo || to.Before(from) {
		return time.Time{}, time.Time{}, false
	}

	return truncateDay(from), truncateDay(to), true
}

// parseCMDate parses a Cost Management date, accepting both the RFC3339
// timestamp the SDK marshals and a bare yyyy-mm-dd.
func parseCMDate(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}

	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}

	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t.UTC(), true
	}

	return time.Time{}, false
}

// truncateDay drops the time-of-day so day stepping lands on midnight
// boundaries.
func truncateDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// isTagKeyGrouping reports whether g groups by a tag key.
func isTagKeyGrouping(g grouping) bool {
	return strings.EqualFold(g.kind, "TagKey")
}

// groupValues resolves one line's values for a grouping. A TagKey grouping
// produces the tag key name and its value (nil when the tag is absent), since
// Azure returns fixed TagKey and TagValue columns; other groupings produce one
// dimension value.
func groupValues(g grouping, line *cost.Line) []any {
	if isTagKeyGrouping(g) {
		value, ok := tagValue(line.Tags, g.name)
		if !ok {
			return []any{g.name, nil}
		}

		return []any{g.name, value}
	}

	return []any{groupValue(g, line)}
}

// tagValue reads the named tag from tags, comparing tag names without regard to
// case and returning the tag value unchanged.
func tagValue(tags map[string]string, name string) (string, bool) {
	if value, ok := tags[name]; ok {
		return value, true
	}

	for key, value := range tags {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}

	return "", false
}

// groupingKey encodes grouping values into a map key that distinguishes a nil
// tag value from an empty string.
func groupingKey(dims []any) string {
	parts := make([]string, len(dims))

	for i, dim := range dims {
		if value, ok := dim.(string); ok {
			parts[i] = "1" + value
		} else {
			parts[i] = "0"
		}
	}

	return strings.Join(parts, keySep)
}

// groupValue resolves one line's value for a non-tag grouping. Dimension
// groupings map onto the discovery attributes the estimator carries. An
// unrecognized dimension resolves to empty, as real Cost Management does when a
// resource has no value for the requested dimension.
func groupValue(g grouping, line *cost.Line) string {
	switch strings.ToLower(g.name) {
	case "servicename":
		return serviceLabel(line.Service)
	case "resourcetype":
		return resourcediscovery.AzureType(line.Service, line.Type)
	case "resourcegroup", "resourcegroupname":
		return resourcediscovery.AzureResourceGroupOf(line.ARN)
	case "resourcelocation":
		return line.Region
	default:
		return ""
	}
}

// serviceServiceNameMap maps a portable service to the Azure Cost Management
// ServiceName meter category a real bill groups it under. Unmapped services
// fall back to the portable name so a grouped query always yields a value.
var serviceServiceNameMap = map[string]string{ //nolint:gochecknoglobals // static lookup table
	"compute":           "Virtual Machines",
	"storage":           "Storage",
	"database":          "Azure Cosmos DB",
	"relationaldb":      "SQL Database",
	"networking":        "Virtual Network",
	"serverless":        "Functions",
	"cache":             "Redis Cache",
	"kubernetes":        "Azure Kubernetes Service",
	"loadbalancer":      "Load Balancer",
	"containerregistry": "Container Registry",
	"databricks":        "Azure Databricks",
	"appservice":        "Azure App Service",
	"dns":               "Azure DNS",
	"secrets":           "Key Vault",
	"logging":           "Log Analytics",
}

func serviceLabel(service string) string {
	if label, ok := serviceServiceNameMap[service]; ok {
		return label
	}

	return service
}
