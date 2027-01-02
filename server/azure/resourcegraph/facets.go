package resourcegraph

import (
	"fmt"
	"sort"
	"strings"
)

// facetRequest is one entry of the request's facets array: an expression
// (a column path such as "location" or "tags.env") and its options.
type facetRequest struct {
	Expression string `json:"expression"`
	Options    struct {
		// Top is a pointer so an explicit out-of-range value can be told apart
		// from an omitted one.
		Top       *int   `json:"$top"`
		Filter    string `json:"filter"`
		SortBy    string `json:"sortBy"`
		SortOrder string `json:"sortOrder"`
	} `json:"options"`
}

// facetCount is one distinct value of a facet expression and how many matched
// rows carry it.
type facetCount struct {
	value any
	count int
}

const (
	facetTopMin = 1
	facetTopMax = 1000

	// codeInvalidColumnNames is the FacetError code Azure answers for an
	// expression that names no column of the matched rows.
	codeInvalidColumnNames = "InvalidColumnNames"
)

// computeFacets counts, for each facet request, how many of rows carry each
// distinct value of its expression. Counting runs over the whole matched set,
// not the returned page. A facet filter narrows the set before counting.
// Values are ordered by count (largest first), then by value, so the output is
// deterministic. Options this package cannot honour are an error, not ignored,
// because ignoring them would return a wrong count.
func computeFacets(rows []row, reqs []facetRequest) ([]any, error) {
	out := make([]any, 0, len(reqs))

	for _, req := range reqs {
		set, err := facetInput(rows, req)
		if err != nil {
			return nil, err
		}

		out = append(out, facetResult(set, req))
	}

	return out, nil
}

// facetInput validates a request's options and returns the rows it counts.
func facetInput(rows []row, req facetRequest) ([]row, error) {
	if req.Expression == "" {
		return nil, invalid("facet expression is required")
	}

	if req.Options.Top != nil && (*req.Options.Top < facetTopMin || *req.Options.Top > facetTopMax) {
		return nil, invalid("facet $top must be between %d and %d", facetTopMin, facetTopMax)
	}

	if req.Options.SortBy != "" || req.Options.SortOrder != "" {
		return nil, invalid("facet sortBy and sortOrder are not supported")
	}

	if strings.TrimSpace(req.Options.Filter) == "" {
		return rows, nil
	}

	q, err := parseKQL("Resources | where " + req.Options.Filter)
	if err != nil {
		return nil, fmt.Errorf("facet filter: %w", err)
	}

	return q.run(rows), nil
}

func facetResult(rows []row, req facetRequest) map[string]any {
	path := strings.Split(req.Expression, ".")

	if len(rows) > 0 && !knownColumn(rows, path) {
		return map[string]any{
			"expression": req.Expression,
			"resultType": "FacetError",
			"errors": []map[string]string{{
				"code":    codeInvalidColumnNames,
				"message": "facet expression '" + req.Expression + "' does not name a column",
			}},
		}
	}

	groups := map[string]*facetCount{}

	for _, r := range rows {
		v := lookupFacet(r, path)
		key := valueString(v)

		if g, ok := groups[key]; ok {
			g.count++
		} else {
			groups[key] = &facetCount{value: v, count: 1}
		}
	}

	counts := make([]facetCount, 0, len(groups))
	for _, g := range groups {
		counts = append(counts, *g)
	}

	sort.Slice(counts, func(i, j int) bool {
		if counts[i].count != counts[j].count {
			return counts[i].count > counts[j].count
		}

		if lessValue(counts[i].value, counts[j].value) {
			return true
		}

		if lessValue(counts[j].value, counts[i].value) {
			return false
		}

		// Values equal under lessValue (for example "Dev" and "dev") still need a
		// fixed order, so repeated requests agree on which one $top keeps.
		return valueString(counts[i].value) < valueString(counts[j].value)
	})

	if top := req.Options.Top; top != nil && *top < len(counts) {
		counts = counts[:*top]
	}

	data := make([]any, 0, len(counts))
	for _, c := range counts {
		data = append(data, map[string]any{req.Expression: c.value, kwCount: c.count})
	}

	return map[string]any{
		"expression":    req.Expression,
		"resultType":    "FacetResult",
		keyTotalRecords: len(groups),
		kwCount:         len(data),
		keyData:         data,
	}
}

// lookupFacet resolves a facet path. A query that projected a nested path
// (project tags.env) stores it as a flat column named tags_env, so when the
// nested lookup finds nothing, the flat name is tried.
func lookupFacet(r row, path []string) any {
	if v := lookup(r, path); v != nil {
		return v
	}

	return getFold(r, strings.Join(path, "_"))
}

// knownColumn reports whether some row has a column the expression can name,
// either as a nested path or as a flat projected column.
func knownColumn(rows []row, path []string) bool {
	head := strings.ToLower(path[0])
	flat := strings.ToLower(strings.Join(path, "_"))

	for _, r := range rows {
		for k := range r {
			lk := strings.ToLower(k)
			if lk == head || lk == flat || strings.HasPrefix(lk, head+"_") {
				return true
			}
		}
	}

	return false
}

// Response keys used by facet and table results.
const (
	keyTotalRecords = "totalRecords"
	keyData         = "data"
	colID           = "id"
	colSubscription = "subscriptionId"
	colTags         = "tags"
)

// tableColumns lists the result columns of a table-format response for a query
// with no project operator, in order. The fixed columns are always present;
// the optional ones appear when at least one row carries them.
var tableColumns = []string{ //nolint:gochecknoglobals // static column order
	colName, colType, colLocation, colGroup, colSubscription, colTags,
	colID, "sku", "managedBy", "kind", "zones", "properties",
}

// tableResult renders rows as the Resource Graph table format: a list of
// typed columns and one positional value array per row. outCols is the output
// column order of the query's last project, count or summarize; when it is nil
// the fixed column list is used.
func tableResult(rows []row, outCols []string) map[string]any {
	names := outCols
	if names == nil {
		names = presentColumns(rows)
	}

	cols := make([]map[string]string, 0, len(names))
	for _, name := range names {
		cols = append(cols, map[string]string{colName: name, "type": columnType(rows, name)})
	}

	values := make([][]any, 0, len(rows))

	for _, r := range rows {
		vals := make([]any, 0, len(names))
		for _, name := range names {
			vals = append(vals, r[name])
		}

		values = append(values, vals)
	}

	return map[string]any{"columns": cols, "rows": values}
}

// presentColumns returns the fixed table columns that at least one row carries.
func presentColumns(rows []row) []string {
	present := map[string]bool{}

	for _, r := range rows {
		for k := range r {
			present[k] = true
		}
	}

	var names []string

	for _, name := range tableColumns {
		if present[name] {
			names = append(names, name)
		}
	}

	if names == nil {
		names = []string{}
	}

	return names
}

// columnType derives a column's Resource Graph type from its first non-null
// value, so an object column such as tags is not declared as a string.
func columnType(rows []row, name string) string {
	for _, r := range rows {
		switch r[name].(type) {
		case nil:
			continue
		case bool:
			return "boolean"
		case int, int64:
			return "integer"
		case float64:
			return "number"
		case map[string]any, map[string]string, []any:
			return "object"
		default:
			return "string"
		}
	}

	return "string"
}
