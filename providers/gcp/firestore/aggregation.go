package firestore

import (
	"context"
	"math/big"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// RunAggregationQuery implements driver.FirestoreDocuments.
//
//nolint:gocritic // hugeParam: the query is a value like every other driver input.
func (m *Mock) RunAggregationQuery(
	ctx context.Context, query driver.FirestoreQuery, aggregations []driver.FirestoreAggregation,
) (*driver.FirestoreAggregationResult, error) {
	if len(query.From) == 0 {
		return nil, errNoFrom()
	}

	if len(aggregations) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "at least one aggregation required")
	}

	aggregations = withAliases(aggregations)

	if err := validateAggregations(aggregations); err != nil {
		return nil, err
	}

	query.Select = nil // a projection must not hide an aggregated field

	docs, err := m.matches(ctx, &query)
	if err != nil {
		return nil, err
	}

	res := &driver.FirestoreAggregationResult{
		Values: make([]any, len(aggregations)), Aliases: make([]string, len(aggregations)),
	}

	for i := range aggregations {
		res.Aliases[i] = aggregations[i].Alias

		if res.Values[i], err = aggregate(&aggregations[i], docs); err != nil {
			return nil, err
		}
	}

	res.ReadTime = m.ReadTime()

	return res, nil
}

func aggregate(a *driver.FirestoreAggregation, docs []map[string]any) (any, error) {
	switch a.Kind {
	case driver.FirestoreCount:
		n := int64(len(docs))
		if a.UpTo != nil {
			n = min(n, *a.UpTo)
		}

		return n, nil
	case driver.FirestoreSum:
		return sumValue(a.Path, docs), nil
	case driver.FirestoreAvg:
		return avgValue(a.Path, docs), nil
	default:
		return nil, cerrors.New(cerrors.InvalidArgument, "aggregation must set one of count/sum/avg")
	}
}

// withAliases returns a copy of the aggregations in which each one without an
// alias is named "field_<n>", where n counts those without one.
func withAliases(in []driver.FirestoreAggregation) []driver.FirestoreAggregation {
	out := slices.Clone(in)
	unnamed := 0

	for i := range out {
		if out[i].Alias == "" {
			unnamed++
			out[i].Alias = "field_" + strconv.Itoa(unnamed)
		}
	}

	return out
}

// validateAggregations refuses a count bound that is not positive and an alias
// used twice.
func validateAggregations(aggregations []driver.FirestoreAggregation) error {
	seen := make(map[string]bool, len(aggregations))

	for i, a := range aggregations {
		if a.UpTo != nil && *a.UpTo <= 0 {
			return cerrors.Newf(cerrors.InvalidArgument,
				"aggregations[%d].count.upTo must be greater than zero, got %d", i, *a.UpTo)
		}

		if seen[a.Alias] {
			return cerrors.Newf(cerrors.InvalidArgument,
				"aggregations[%d]: alias %q is not unique across all aggregation aliases", i, a.Alias)
		}

		seen[a.Alias] = true
	}

	return nil
}

// sumValue sums the numeric values of a field across the documents, ignoring
// documents where the field is absent or non-numeric. It returns an integer when
// every summand is an integer and the total fits int64, otherwise a double (NaN
// if any value is NaN). An empty numeric set sums to integer 0, as in Firestore.
func sumValue(path string, docs []map[string]any) any {
	intSum, floatSum, sawFloat := new(big.Int), 0.0, false

	for _, d := range docs {
		switch v := resolveField(d, path).(type) {
		case int64:
			intSum.Add(intSum, big.NewInt(v))
			floatSum += float64(v)
		case float64:
			floatSum, sawFloat = floatSum+v, true
		}
	}

	if !sawFloat && intSum.IsInt64() {
		return intSum.Int64()
	}

	return floatSum
}

// avgValue averages the numeric values of a field. It returns a double, or null
// when no document has a numeric value for the field (matching Firestore, whose
// average over an empty numeric set is NULL rather than 0).
func avgValue(path string, docs []map[string]any) any {
	var sum float64

	count := 0

	for _, d := range docs {
		f, _, ok := numericField(d, path)
		if !ok {
			continue
		}

		sum += f
		count++
	}

	if count == 0 {
		return nil
	}

	return sum / float64(count)
}

// numericField resolves a document field to a float, reporting whether the
// stored value was an integer (int64) and whether it was numeric at all.
func numericField(item map[string]any, path string) (f float64, isInt, ok bool) {
	switch v := resolveField(item, path).(type) {
	case int64:
		return float64(v), true, true
	case float64:
		return v, false, true
	default:
		return 0, false, false
	}
}
