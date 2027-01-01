// Package costmanagement serves the Azure Cost Management query API
// (Microsoft.CostManagement/query) for the armcostmanagement SDK's
// QueryClient.Usage. It decodes the query and renders the columns and rows; the
// cost driver prices the resources and groups them.
package costmanagement

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/cost/driver"
)

// pathSuffix is the well-known Cost Management query URL tail. The SDK targets
// /{scope}/providers/Microsoft.CostManagement/query where {scope} is a
// subscription, resource group, management group, or billing scope; the scope
// prefix and the api-version query string vary, so we match on the suffix. The
// Microsoft.CostManagement provider name is disjoint from every other Azure
// handler (ResourceGraph, resourcegroups, tags, locks, …), so this cannot
// shadow them.
const pathSuffix = "/providers/Microsoft.CostManagement/query"

// resultName is the query result's resource name. Real Cost Management returns
// a per-request GUID here; a fixed value keeps the emulator deterministic and
// no client keys off it.
const resultName = "cloudemu-cost-query"

// Handler serves Cost Management query requests.
type Handler struct {
	costs driver.CostManagement
}

// New returns a Cost Management handler over costs.
func New(costs driver.CostManagement) *Handler {
	return &Handler{costs: costs}
}

// claims accepts POST requests whose path ends with the Cost Management query
// suffix, at any scope.
func (*Handler) claims(r *http.Request) bool {
	return strings.HasSuffix(r.URL.Path, pathSuffix)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes("Microsoft.CostManagement", h.claims, "query")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "POST required"))

		return
	}

	var def queryDefinition
	if !azurearm.DecodeJSON(w, r, &def) {
		return
	}

	scope := strings.TrimSuffix(r.URL.Path, pathSuffix)

	res, err := h.costs.QueryUsage(r.Context(), scope, def.query())
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	columns := make([]column, 0, len(res.Columns))
	for _, c := range res.Columns {
		columns = append(columns, column(c))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{
		"id":   scope + "/providers/Microsoft.CostManagement/Query/" + resultName,
		"name": resultName,
		"type": "microsoft.costmanagement/Query",
		"properties": map[string]any{
			"nextLink": nil,
			"columns":  columns,
			"rows":     res.Rows,
		},
	})
}

// queryDefinition is the subset of the SDK QueryDefinition this handler reads.
// Only the fields that change the shape of the response are decoded: the
// granularity, grouping and aggregation column names, plus the timeframe (and,
// for a Custom timeframe, the explicit time period) that bound how many daily
// buckets a granular query spreads across. Filters are accepted and ignored
// because the emulator holds a single point-in-time estate.
type queryDefinition struct {
	Type       string        `json:"type"`
	Timeframe  string        `json:"timeframe"`
	TimePeriod *timePeriod   `json:"timePeriod"`
	Dataset    *queryDataset `json:"dataset"`
}

// queryDataset is the dataset object of a query. A nil Dataset means the
// request omitted it, which Azure refuses.
type queryDataset struct {
	Granularity string                     `json:"granularity"`
	Aggregation map[string]aggregationSpec `json:"aggregation"`
	Grouping    []groupingSpec             `json:"grouping"`
}

// query returns the definition as the driver takes it.
func (d *queryDefinition) query() *driver.QueryDefinition {
	out := &driver.QueryDefinition{
		Type: d.Type, Timeframe: d.Timeframe, DatasetPresent: d.Dataset != nil,
	}

	if d.TimePeriod != nil {
		out.From, out.To = d.TimePeriod.From, d.TimePeriod.To
	}

	if d.Dataset != nil {
		out.Granularity = d.Dataset.Granularity
		out.Aggregation = make(map[string]driver.Aggregation, len(d.Dataset.Aggregation))

		for alias, a := range d.Dataset.Aggregation {
			out.Aggregation[alias] = driver.Aggregation(a)
		}

		for _, g := range d.Dataset.Grouping {
			out.Grouping = append(out.Grouping, driver.Grouping(g))
		}
	}

	return out
}

// timePeriod is the explicit [from, to] window a Custom timeframe supplies. The
// SDK marshals both bounds as RFC3339 timestamps.
type timePeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type aggregationSpec struct {
	Name     string `json:"name"`
	Function string `json:"function"`
}

type groupingSpec struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

// column is one Cost Management result column descriptor.
type column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Compile-time check that Handler implements the Routes and ServeHTTP pair the
// dispatch chain expects.
var _ interface {
	Routes() []server.Route
	http.Handler
} = (*Handler)(nil)
