package firestore

import (
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// runAggregationQueryRequest mirrors google.firestore.v1.RunAggregationQueryRequest:
// an underlying structured query plus a set of aggregations to compute over its
// results.
type runAggregationQueryRequest struct {
	StructuredAggregationQuery structuredAggregationQuery `json:"structuredAggregationQuery"`
}

type structuredAggregationQuery struct {
	StructuredQuery structuredQuery `json:"structuredQuery"`
	Aggregations    []aggregation   `json:"aggregations"`
}

// aggregation is one aliased aggregate operator. Exactly one of Count/Sum/Avg
// is set per entry.
type aggregation struct {
	Alias string    `json:"alias"`
	Count *countAgg `json:"count"`
	Sum   *fieldAgg `json:"sum"`
	Avg   *fieldAgg `json:"avg"`
}

// countAgg is a COUNT operator; UpTo optionally caps how far the count runs
// (Firestore's count(up_to)).
type countAgg struct {
	UpTo *aggInt64 `json:"upTo"`
}

// fieldAgg is a SUM or AVG operator over a single document field.
type fieldAgg struct {
	Field fieldRef `json:"field"`
}

// aggInt64 decodes a google.protobuf.Int64Value sent either as a JSON string
// ("1000", the proto3 JSON mapping the REST client uses) or a bare number.
type aggInt64 int64

func (a *aggInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == jsonNull {
		return nil
	}

	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}

	*a = aggInt64(n)

	return nil
}

// aggregationResponseEntry mirrors google.firestore.v1.RunAggregationQueryResponse.
// Firestore aggregation has no GROUP BY, so exactly one entry is streamed.
type aggregationResponseEntry struct {
	Result   aggregationResultBody `json:"result"`
	ReadTime string                `json:"readTime"`
}

type aggregationResultBody struct {
	AggregateFields map[string]value `json:"aggregateFields"`
}

// runAggregationQuery handles POST .../documents:runAggregationQuery. It runs
// the underlying structured query, then computes COUNT/SUM/AVG over the matched
// documents and returns a single aggregation result row.
func (h *Handler) runAggregationQuery(w http.ResponseWriter, r *http.Request, base string) {
	var req runAggregationQueryRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	saq := &req.StructuredAggregationQuery

	if len(saq.StructuredQuery.From) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from clause required")
		return
	}

	if len(saq.Aggregations) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "at least one aggregation required")
		return
	}

	aliases, aerr := aggregateAliases(saq.Aggregations)
	if aerr != nil {
		aerr.write(w)
		return
	}

	docs, err := h.aggregationMatches(r, base, &saq.StructuredQuery)
	if err != nil {
		writeErr(w, err)
		return
	}

	fields, err := computeAggregates(saq.Aggregations, aliases, docs)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, []aggregationResponseEntry{{
		Result:   aggregationResultBody{AggregateFields: fields},
		ReadTime: h.readTime(),
	}})
}

// aggregationMatches resolves the underlying structured query to the set of
// documents the aggregates run over: it applies the where clause plus the
// non-select shaping (order/cursor/offset/limit). Select is intentionally
// skipped so the aggregated fields survive. A never-written collection has no
// driver table; real Firestore aggregates to zero rows rather than erroring, so
// NotFound is treated as an empty match.
func (h *Handler) aggregationMatches(r *http.Request, base string, q *structuredQuery) ([]map[string]any, error) {
	p, perr := parseFirestorePath(base)
	if perr != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, perr.Error())
	}

	if aerr := validateQuery(q); aerr != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, aerr.msg)
	}

	if aerr := validateNameRefs(q, p); aerr != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, aerr.msg)
	}

	node, ferr := buildFilterNode(q.Where)
	if ferr != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, cerrors.Message(ferr))
	}

	// A collection-group aggregation (allDescendants) counts/sums across every
	// collection with the given id at any depth, not just the one directly under
	// the parent; otherwise it scans the single collection under the parent.
	var (
		items []map[string]any
		serr  error
	)

	if q.From[0].AllDescendants {
		items, serr = h.scanCollectionGroup(r.Context(), p, q.From[0].CollectionID)
	} else {
		p.collection = joinPath(p.parentPath(), q.From[0].CollectionID)
		p.documentID = ""
		items, serr = h.scanCollectionItems(r.Context(), p.tableKey())
		items = tagItems(items, p.collection)
	}

	if serr != nil {
		return nil, serr
	}

	matched, merr := filterDocuments(items, node)
	if merr != nil {
		return nil, merr
	}

	shape := *q
	shape.Select = nil

	return shapeResults(matched, &shape), nil
}

// computeAggregates evaluates every aggregation against the matched documents,
// keyed by its name in aliases.
func computeAggregates(aggs []aggregation, aliases []string, docs []map[string]any) (map[string]value, error) {
	out := make(map[string]value, len(aggs))

	for i := range aggs {
		v, err := computeOne(aggs[i], docs)
		if err != nil {
			return nil, err
		}

		out[aliases[i]] = v
	}

	return out, nil
}

// aggregateAliases returns the result name of every aggregation: its alias, or
// "field_<n>" where n counts the aggregations without one. It rejects a
// count.upTo that is not positive and a name used twice.
func aggregateAliases(aggs []aggregation) ([]string, *apiError) {
	aliases := make([]string, 0, len(aggs))
	seen := make(map[string]bool, len(aggs))
	unnamed := 0

	for i := range aggs {
		if c := aggs[i].Count; c != nil && c.UpTo != nil && *c.UpTo <= 0 {
			return nil, invalidArgument(fmt.Sprintf("aggregations[%d].count.upTo must be greater than zero, got %d", i, *c.UpTo))
		}

		alias := aggs[i].Alias
		if alias == "" {
			unnamed++
			alias = "field_" + strconv.Itoa(unnamed)
		}

		if seen[alias] {
			return nil, invalidArgument(fmt.Sprintf("aggregations[%d]: alias %q is not unique across all aggregation aliases", i, alias))
		}

		seen[alias] = true

		aliases = append(aliases, alias)
	}

	return aliases, nil
}

func computeOne(a aggregation, docs []map[string]any) (value, error) {
	switch {
	case a.Count != nil:
		return countValue(a.Count, len(docs)), nil
	case a.Sum != nil:
		return sumValue(a.Sum.Field.FieldPath, docs), nil
	case a.Avg != nil:
		return avgValue(a.Avg.Field.FieldPath, docs), nil
	default:
		return value{}, cerrors.New(cerrors.InvalidArgument, "aggregation must set one of count/sum/avg")
	}
}

// countValue returns the matched-document count, capped at UpTo when the client
// supplied a count(up_to) bound.
func countValue(c *countAgg, n int) value {
	if c.UpTo != nil {
		if cap64 := int64(*c.UpTo); int64(n) > cap64 {
			n = int(cap64)
		}
	}

	return intValue(int64(n))
}

// sumValue sums the numeric values of a field across the documents, ignoring
// documents where the field is absent or non-numeric. It returns an integer
// when every summand is an integer and the total fits int64, otherwise a double
// (NaN if any value is NaN). An empty numeric set sums to integer 0, matching
// real Firestore.
func sumValue(path string, docs []map[string]any) value {
	var (
		intSum   big.Int // exact, so only the final total can overflow int64
		floatSum float64
		sawFloat bool
	)

	for _, d := range docs {
		switch v := resolveField(d, path).(type) {
		case int64:
			intSum.Add(&intSum, big.NewInt(v))
		case float64:
			floatSum += v
			sawFloat = true
		}
	}

	if !sawFloat && intSum.IsInt64() {
		return intValue(intSum.Int64())
	}

	total, _ := intSum.Float64()

	return doubleValue(total + floatSum)
}

// avgValue averages the numeric values of a field. It returns a double, or null
// when no document has a numeric value for the field (matching Firestore, whose
// average over an empty numeric set is NULL rather than 0).
func avgValue(path string, docs []map[string]any) value {
	var sum float64

	count := 0

	for _, d := range docs {
		f, ok := numericField(d, path)
		if !ok {
			continue
		}

		sum += f
		count++
	}

	if count == 0 {
		return nullValue()
	}

	return doubleValue(sum / float64(count))
}

// numericField resolves a document field to a float, reporting whether the
// stored value was numeric.
func numericField(item map[string]any, path string) (f float64, ok bool) {
	switch v := resolveField(item, path).(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func intValue(n int64) value {
	s := strconv.FormatInt(n, 10)

	return value{IntegerValue: &s}
}

func doubleValue(f float64) value {
	return value{DoubleValue: &f}
}

// nullValueName is the sentinel Firestore uses for a NullValue field.
const nullValueName = "NULL_VALUE"

func nullValue() value {
	s := nullValueName

	return value{NullValue: &s}
}
