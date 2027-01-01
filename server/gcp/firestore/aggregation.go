package firestore

import (
	"net/http"
	"strconv"
	"strings"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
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
	if s == "" || s == "null" {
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

// runAggregationQuery handles POST .../documents:runAggregationQuery. The answer
// is a single row.
func (h *Handler) runAggregationQuery(w http.ResponseWriter, r *http.Request, base string) {
	var req runAggregationQueryRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	saq := &req.StructuredAggregationQuery

	p, perr := parseFirestorePath(base)
	if perr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", perr.Error())
		return
	}

	aggregations := driverAggregations(saq.Aggregations)

	res, err := h.docs.RunAggregationQuery(r.Context(), driverQuery(p, &saq.StructuredQuery), aggregations)
	if err != nil {
		writeErr(w, err)
		return
	}

	fields := make(map[string]value, len(res.Values))
	for i, v := range res.Values {
		fields[aggregations[i].Alias] = goValueToFirestore(v)
	}

	writeJSON(w, http.StatusOK, []aggregationResponseEntry{{
		Result:   aggregationResultBody{AggregateFields: fields},
		ReadTime: wireTime(res.ReadTime),
	}})
}

// driverAggregations decodes the aggregations of a request. One that sets no
// operator keeps the zero kind, which the driver refuses. One without an alias
// is named "field_<n>", where n counts those without one.
func driverAggregations(in []aggregation) []dbdriver.FirestoreAggregation {
	out := make([]dbdriver.FirestoreAggregation, len(in))
	unnamed := 0

	for i := range in {
		switch a := &in[i]; {
		case a.Count != nil:
			out[i] = dbdriver.FirestoreAggregation{Kind: dbdriver.FirestoreCount, UpTo: (*int64)(a.Count.UpTo)}
		case a.Sum != nil:
			out[i] = dbdriver.FirestoreAggregation{Kind: dbdriver.FirestoreSum, Path: a.Sum.Field.FieldPath}
		case a.Avg != nil:
			out[i] = dbdriver.FirestoreAggregation{Kind: dbdriver.FirestoreAvg, Path: a.Avg.Field.FieldPath}
		}

		out[i].Alias = in[i].Alias
		if out[i].Alias == "" {
			unnamed++
			out[i].Alias = "field_" + strconv.Itoa(unnamed)
		}
	}

	return out
}
