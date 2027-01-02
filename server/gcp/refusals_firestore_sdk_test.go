package gcp_test

import (
	"context"
	"slices"

	"google.golang.org/api/firestore/v1"
	"google.golang.org/api/option"
)

const (
	refusalDatabase  = "projects/demo/databases/(default)"
	refusalDocuments = refusalDatabase + "/documents"
)

func queryCollection() []*firestore.CollectionSelector {
	return []*firestore.CollectionSelector{{CollectionId: "c"}}
}

// intList is an array value of n integers.
func intList(n int) *firestore.Value {
	return &firestore.Value{ArrayValue: &firestore.ArrayValue{Values: slices.Repeat([]*firestore.Value{{IntegerValue: 1}}, n)}}
}

func fieldQuery(op string, v *firestore.Value) *firestore.Filter {
	return &firestore.Filter{FieldFilter: &firestore.FieldFilter{Field: &firestore.FieldReference{FieldPath: "a"}, Op: op, Value: v}}
}

func compositeQuery(op string, filters ...*firestore.Filter) *firestore.Filter {
	return &firestore.Filter{CompositeFilter: &firestore.CompositeFilter{Op: op, Filters: filters}}
}

func nameQuery(v *firestore.Value) *firestore.Filter {
	f := fieldQuery("EQUAL", v)
	f.FieldFilter.Field.FieldPath = "__name__"

	return f
}

func firestoreCall[R any](do func(*firestore.Service) (R, error)) func(context.Context, option.ClientOption) error {
	return sdkCall(firestore.NewService, do)
}

// badQueries sends queries, writes and admin requests that Firestore refuses.
func badQueries() []refusal {
	query := func(q *firestore.StructuredQuery) func(context.Context, option.ClientOption) error {
		return firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.RunQuery(refusalDocuments, &firestore.RunQueryRequest{StructuredQuery: q}).Do()
		})
	}
	where := func(f *firestore.Filter) func(context.Context, option.ClientOption) error {
		return query(&firestore.StructuredQuery{From: queryCollection(), Where: f})
	}
	aggregate := func(q *firestore.StructuredAggregationQuery) func(context.Context, option.ClientOption) error {
		return firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.RunAggregationQuery(refusalDocuments,
				&firestore.RunAggregationQueryRequest{StructuredAggregationQuery: q}).Do()
		})
	}
	group := []*firestore.CollectionSelector{{CollectionId: "c", AllDescendants: true}}
	partition := func(q *firestore.StructuredQuery, count int64) func(context.Context, option.ClientOption) error {
		return firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.PartitionQuery(refusalDocuments,
				&firestore.PartitionQueryRequest{StructuredQuery: q, PartitionCount: count}).Do()
		})
	}
	count := []*firestore.Aggregation{{Count: &firestore.Count{}}}

	return []refusal{
		{"firestore query without from", query(&firestore.StructuredQuery{})},
		{"firestore query negative limit", query(&firestore.StructuredQuery{From: queryCollection(), Limit: -1})},
		{"firestore query negative offset", query(&firestore.StructuredQuery{From: queryCollection(), Offset: -1})},
		{"firestore query cursor", query(&firestore.StructuredQuery{
			From: queryCollection(), StartAt: &firestore.Cursor{Values: intList(2).ArrayValue.Values},
		})},
		{"firestore query disjunctions", where(fieldQuery("IN", intList(31)))},
		{"firestore query not-in values", where(fieldQuery("NOT_IN", intList(11)))},
		{"firestore query two negations", where(compositeQuery("AND", fieldQuery("NOT_EQUAL", intList(1)), fieldQuery("NOT_IN", intList(1))))},
		{"firestore query not-in with in", where(compositeQuery("AND", fieldQuery("IN", intList(1)), fieldQuery("NOT_IN", intList(1))))},
		{"firestore query name filter", where(nameQuery(intList(1)))},
		{"firestore query name of another database", where(nameQuery(&firestore.Value{
			ReferenceValue: "projects/demo/databases/other/documents/c/d",
		}))},
		{"firestore query name of no document", where(nameQuery(&firestore.Value{ReferenceValue: refusalDocuments + "/c"}))},
		{"firestore query name of no database", where(nameQuery(&firestore.Value{ReferenceValue: "c/d"}))},
		{"firestore query cursor of another database", query(&firestore.StructuredQuery{
			From: queryCollection(),
			EndAt: &firestore.Cursor{Values: []*firestore.Value{{
				ReferenceValue: "projects/demo/databases/other/documents/c/d",
			}}},
		})},
		{"firestore query operator", where(fieldQuery("BAD", intList(1)))},
		{"firestore query empty list", where(fieldQuery("IN", intList(0)))},
		{"firestore query composite operator", where(compositeQuery("BAD", fieldQuery("IN", intList(1))))},
		{"firestore query unary operator", where(&firestore.Filter{UnaryFilter: &firestore.UnaryFilter{
			Field: &firestore.FieldReference{FieldPath: "a"}, Op: "IS_NAN",
		}})},
		{"firestore aggregation without from", aggregate(&firestore.StructuredAggregationQuery{
			StructuredQuery: &firestore.StructuredQuery{}, Aggregations: count,
		})},
		{"firestore aggregation without operator", aggregate(&firestore.StructuredAggregationQuery{
			StructuredQuery: &firestore.StructuredQuery{From: queryCollection()},
		})},
		{"firestore aggregation of no kind", aggregate(&firestore.StructuredAggregationQuery{
			StructuredQuery: &firestore.StructuredQuery{From: queryCollection()}, Aggregations: []*firestore.Aggregation{{Alias: "x"}},
		})},
		{"firestore aggregation negative limit", aggregate(&firestore.StructuredAggregationQuery{
			StructuredQuery: &firestore.StructuredQuery{From: queryCollection(), Limit: -1}, Aggregations: count,
		})},
		{"firestore partition count", partition(&firestore.StructuredQuery{From: group}, 0)},
		{"firestore partition of one collection", partition(&firestore.StructuredQuery{From: queryCollection()}, 2)},
		{"firestore partition with a limit", partition(&firestore.StructuredQuery{From: group, Limit: 5}, 2)},
		{"firestore partition order", partition(&firestore.StructuredQuery{From: group, OrderBy: []*firestore.Order{{
			Field: &firestore.FieldReference{FieldPath: "a"},
		}}}, 2)},
	}
}

// badDocuments writes and reads documents, and manages databases, in ways
// Firestore refuses.
func badDocuments() []refusal {
	const elsewhere = "projects/demo/databases/other/documents/c/d"

	write := []*firestore.Write{{Update: &firestore.Document{Name: elsewhere}}}
	create := func(db *firestore.GoogleFirestoreAdminV1Database) func(context.Context, option.ClientOption) error {
		return firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Create("projects/demo", db).DatabaseId("refused").Do()
		})
	}
	index := func(i *firestore.GoogleFirestoreAdminV1Index) func(context.Context, option.ClientOption) error {
		return firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.CollectionGroups.Indexes.Create(refusalDatabase+"/collectionGroups/c", i).Do()
		})
	}
	indexField := func(f *firestore.GoogleFirestoreAdminV1IndexField) *firestore.GoogleFirestoreAdminV1Index {
		return &firestore.GoogleFirestoreAdminV1Index{Fields: []*firestore.GoogleFirestoreAdminV1IndexField{f}}
	}
	export := func(database, uri string) func(context.Context, option.ClientOption) error {
		return firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.ExportDocuments("projects/demo/databases/"+database,
				&firestore.GoogleFirestoreAdminV1ExportDocumentsRequest{OutputUriPrefix: uri}).Do()
		})
	}

	return []refusal{
		{"firestore commit to another database", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.Commit(refusalDatabase, &firestore.CommitRequest{Writes: write}).Do()
		})},
		{"firestore commit to no document", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.Commit(refusalDatabase,
				&firestore.CommitRequest{Writes: []*firestore.Write{{Delete: refusalDocuments + "/c"}}}).Do()
		})},
		{"firestore batch write to another database", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.BatchWrite(refusalDatabase, &firestore.BatchWriteRequest{Writes: write}).Do()
		})},
		{"firestore batch get from another database", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.BatchGet(refusalDatabase,
				&firestore.BatchGetDocumentsRequest{Documents: []string{elsewhere}}).Do()
		})},
		{"firestore patch with another name", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.Patch(refusalDocuments+"/c/d", &firestore.Document{Name: elsewhere}).Do()
		})},
		{"firestore nested array", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.Patch(refusalDocuments+"/c/d", &firestore.Document{
				Fields: map[string]firestore.Value{"a": {ArrayValue: &firestore.ArrayValue{Values: []*firestore.Value{intList(1)}}}},
			}).Do()
		})},
		{"firestore documents of a missing database", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.Get("projects/demo/databases/none/documents/c/d").Do()
		})},
		{"firestore commit to a missing database", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Documents.Commit("projects/demo/databases/none", &firestore.CommitRequest{}).Do()
		})},
		{"firestore database type", create(&firestore.GoogleFirestoreAdminV1Database{LocationId: "nam5", Type: "BAD"})},
		{"firestore database concurrency", create(&firestore.GoogleFirestoreAdminV1Database{LocationId: "nam5", ConcurrencyMode: "BAD"})},
		{"firestore patched database protection", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.Patch("projects/demo/databases/none",
				&firestore.GoogleFirestoreAdminV1Database{DeleteProtectionState: "BAD"}).Do()
		})},
		{"firestore index scope", index(&firestore.GoogleFirestoreAdminV1Index{QueryScope: "BAD"})},
		{"firestore index API", index(&firestore.GoogleFirestoreAdminV1Index{ApiScope: "BAD"})},
		{"firestore index order", index(indexField(&firestore.GoogleFirestoreAdminV1IndexField{FieldPath: "a", Order: "BAD"}))},
		{"firestore index array", index(indexField(&firestore.GoogleFirestoreAdminV1IndexField{FieldPath: "a", ArrayConfig: "BAD"}))},
		{"firestore field index scope", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.CollectionGroups.Fields.Patch(refusalDatabase+"/collectionGroups/c/fields/a",
				&firestore.GoogleFirestoreAdminV1Field{IndexConfig: &firestore.GoogleFirestoreAdminV1IndexConfig{
					Indexes: []*firestore.GoogleFirestoreAdminV1Index{{QueryScope: "BAD"}},
				}}).Do()
		})},
		{"firestore export address", export("(default)", "s3://b")},
		{"firestore export of a missing database", export("none", "gs://b")},
		{"firestore import address", firestoreCall(func(s *firestore.Service) (any, error) {
			return s.Projects.Databases.ImportDocuments(refusalDatabase,
				&firestore.GoogleFirestoreAdminV1ImportDocumentsRequest{InputUriPrefix: "s3://b"}).Do()
		})},
	}
}
