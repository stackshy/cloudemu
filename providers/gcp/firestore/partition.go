package firestore

import (
	"context"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// PartitionQuery implements driver.FirestoreDocuments.
//
//nolint:gocritic // hugeParam: the query is a value like every other driver input.
func (m *Mock) PartitionQuery(ctx context.Context, query driver.FirestoreQuery, count int) ([]string, error) {
	if err := checkQueryArrays(&query); err != nil {
		return nil, err
	}

	if err := m.CheckDatabase(query.Project, query.Database); err != nil {
		return nil, err
	}

	if err := validatePartitionQuery(&query, count); err != nil {
		return nil, err
	}

	items, err := m.selected(ctx, &query)
	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool { return compareNames(itemName(items[i]), itemName(items[j])) < 0 })

	var out []string

	n := min(count, len(items)-1)
	for i := 1; i <= n; i++ {
		out = append(out, driver.FirestoreDatabaseName(query.Project, query.Database)+"/documents/"+itemName(items[i*len(items)/(n+1)]))
	}

	return out, nil
}

func validatePartitionQuery(q *driver.FirestoreQuery, count int) error {
	switch {
	case count <= 0:
		return cerrors.New(cerrors.InvalidArgument, "partitionCount must be positive")
	case len(q.From) != 1 || !q.From[0].AllDescendants:
		return cerrors.New(cerrors.InvalidArgument, "partitionQuery requires a collection group query (allDescendants)")
	case hasUnpartitionableClause(q):
		return cerrors.New(cerrors.InvalidArgument, "partitionQuery does not support filters, limits, offsets, cursors or projections")
	}

	for _, o := range q.OrderBy {
		if o.Path != fieldName || o.Descending {
			return cerrors.New(cerrors.InvalidArgument, "partitionQuery only supports ordering by __name__ ascending")
		}
	}

	return nil
}

func hasUnpartitionableClause(q *driver.FirestoreQuery) bool {
	bounded := q.StartAt != nil || q.EndAt != nil || q.HasLimit || q.Limit != 0 || q.Offset != 0

	return bounded || q.Where != nil || q.Select != nil
}
