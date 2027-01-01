package firestore

import (
	"context"
	"math"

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

	query.Select = nil // a projection must not hide an aggregated field

	docs, err := m.matches(ctx, &query)
	if err != nil {
		return nil, err
	}

	res := &driver.FirestoreAggregationResult{Values: make([]any, len(aggregations))}

	for i := range aggregations {
		if res.Values[i], err = aggregate(&aggregations[i], docs); err != nil {
			return nil, err
		}
	}

	if res.Transaction, err = m.recordQuery(&query, docs); err != nil {
		return nil, err
	}

	res.ReadTime = m.ReadTime()

	return res, nil
}

func aggregate(a *driver.FirestoreAggregation, docs []map[string]any) (any, error) {
	switch a.Kind {
	case driver.FirestoreCount:
		n := int64(len(docs))
		if a.UpTo != nil && *a.UpTo >= 0 {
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

// sumValue sums the numeric values of a field across the documents, ignoring
// documents where the field is absent or non-numeric. It returns an integer
// when every summand is an integer and the total neither overflows int64 nor
// involves a floating value; otherwise a double (NaN if any value is NaN). An
// empty numeric set sums to integer 0, matching real Firestore.
func sumValue(path string, docs []map[string]any) any {
	intSum, floatSum, sawFloat, overflow, sawNaN := accumulateSum(path, docs)

	switch {
	case sawNaN:
		return math.NaN()
	case sawFloat || overflow:
		return floatSum
	default:
		return intSum
	}
}

func accumulateSum(path string, docs []map[string]any) (intSum int64, floatSum float64, sawFloat, overflow, sawNaN bool) {
	for _, d := range docs {
		f, isInt, ok := numericField(d, path)
		if !ok {
			continue
		}

		floatSum += f

		if math.IsNaN(f) {
			sawNaN = true
		}

		if !isInt {
			sawFloat = true
			continue
		}

		if s, ok := addInt64(intSum, int64(f)); ok {
			intSum = s
		} else {
			overflow = true
		}
	}

	return intSum, floatSum, sawFloat, overflow, sawNaN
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

// addInt64 adds two int64 values, reporting false on signed overflow.
func addInt64(a, b int64) (int64, bool) {
	s := a + b
	if (b > 0 && s < a) || (b < 0 && s > a) {
		return 0, false
	}

	return s, true
}
