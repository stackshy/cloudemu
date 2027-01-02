package resourcegraph

import (
	"sort"
	"strings"
)

// facetRequest is one entry of the request's facets array: an expression
// (a column path such as "location" or "tags.env") and its options.
type facetRequest struct {
	Expression string `json:"expression"`
	Options    struct {
		Top int `json:"$top"`
	} `json:"options"`
}

// facetCount is one distinct value of a facet expression and how many matched
// rows carry it.
type facetCount struct {
	value any
	count int
}

// computeFacets counts, for each facet request, how many of rows carry each
// distinct value of its expression. Counting runs over the whole matched set,
// not the returned page. Values are ordered by count (largest first), then by
// value, so the output is deterministic.
func computeFacets(rows []row, reqs []facetRequest) []any {
	out := make([]any, 0, len(reqs))

	for _, req := range reqs {
		out = append(out, facetResult(rows, req))
	}

	return out
}

func facetResult(rows []row, req facetRequest) map[string]any {
	path := strings.Split(req.Expression, ".")
	groups := map[string]*facetCount{}

	for _, r := range rows {
		v := lookup(r, path)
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

		return lessValue(counts[i].value, counts[j].value)
	})

	if top := req.Options.Top; top > 0 && top < len(counts) {
		counts = counts[:top]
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

// checkFacetColumns rejects a facet over a column that no row carries and the
// renderer never emits. Such a facet would count every row under one empty
// value, a wrong answer where Resource Graph reports an error. rows is the whole
// set before filtering, so a known column with no matches still answers.
func checkFacetColumns(rows []row, reqs []facetRequest) error {
	known := map[string]bool{}

	for _, name := range tableColumns {
		known[strings.ToLower(name)] = true
	}

	for _, r := range rows {
		for k := range r {
			known[strings.ToLower(k)] = true
		}
	}

	for _, req := range reqs {
		head := strings.Split(req.Expression, ".")[0]
		if !known[strings.ToLower(head)] {
			return invalid("facet column '%s' is not a known column", head)
		}
	}

	return nil
}

// Response keys used by facet and table results.
const (
	keyTotalRecords = "totalRecords"
	keyData         = "data"
	colID           = "id"
	colSubscription = "subscriptionId"
	colTags         = "tags"
)

// tableColumns lists the result columns of a table-format response, in order.
// The fixed columns are always present; the optional ones appear when at least
// one row carries them.
var tableColumns = []string{ //nolint:gochecknoglobals // static column order
	colName, colType, colLocation, colGroup, colSubscription, colTags,
	colID, "sku", "managedBy", "kind", "zones", "properties",
}

// tableResult renders rows as the Resource Graph table format: a list of
// typed columns and one positional value array per row.
func tableResult(rows []row) map[string]any {
	present := map[string]bool{}

	for _, r := range rows {
		for k := range r {
			present[k] = true
		}
	}

	names := make([]string, 0, len(present))
	fixed := map[string]bool{}

	for _, name := range tableColumns {
		fixed[name] = true

		if present[name] {
			names = append(names, name)
		}
	}

	// A projected alias or a summarized count is not one of the fixed columns.
	// It follows them, in name order, instead of being dropped.
	var extra []string

	for name := range present {
		if !fixed[name] {
			extra = append(extra, name)
		}
	}

	sort.Strings(extra)
	names = append(names, extra...)

	cols := make([]map[string]string, 0, len(names))
	for _, name := range names {
		cols = append(cols, map[string]string{colName: name, "type": "string"})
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
