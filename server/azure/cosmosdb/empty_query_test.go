package cosmosdb_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
)

// TestQueryWithoutRowsAnswersAnEmptyList checks that a query without rows
// answers "Documents": [], on both the document paged and the offset paged path.
// The Python SDK fails on null.
func TestQueryWithoutRowsAnswersAnEmptyList(t *testing.T) {
	ctx := context.Background()
	env := newRawCosmos(t)
	createDoc(ctx, t, env.container(ctx, t), "a", map[string]any{"id": "1", "pk": "a", "name": "Bob", "n": 5})

	tests := []struct {
		name         string
		query        string
		partition    string
		continuation string
	}{
		{name: "no match", query: "SELECT * FROM c WHERE c.id = 'nope'"},
		{name: "partition without documents", query: "SELECT * FROM c", partition: `["b"]`},
		{name: "undefined value", query: "SELECT VALUE c.missing FROM c"},
		{name: "no match with order by", query: "SELECT * FROM c WHERE c.id = 'nope' ORDER BY c.n"},
		{name: "no match with distinct", query: "SELECT DISTINCT c.name FROM c WHERE c.id = 'nope'"},
		{name: "no match with top", query: "SELECT TOP 1 * FROM c WHERE c.id = 'nope'"},
		{name: "offset past the last row", query: "SELECT * FROM c OFFSET 5 LIMIT 5"},
		{name: "no match with group by", query: "SELECT c.pk, COUNT(1) AS n FROM c WHERE c.id = 'nope' GROUP BY c.pk"},
		{name: "offset past the last group", query: "SELECT c.pk, COUNT(1) AS n FROM c GROUP BY c.pk OFFSET 5 LIMIT 5"},
		{name: "continuation past the last row", query: "SELECT * FROM c ORDER BY c.n", continuation: "5"},
		{name: "sum over no documents", query: "SELECT VALUE SUM(c.n) FROM c WHERE c.id = 'nope'"},
		{name: "sum over no numbers", query: "SELECT VALUE SUM(c.missing) FROM c"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"query": tt.query})
			if err != nil {
				t.Fatal(err)
			}

			headers := map[string]string{"X-Ms-Documentdb-Isquery": "true"}
			if tt.partition != "" {
				headers["X-Ms-Documentdb-Partitionkey"] = tt.partition
			}

			if tt.continuation != "" {
				headers["X-Ms-Continuation"] = tt.continuation
			}

			status, got := env.do(t, http.MethodPost, "/dbs/semdb/colls/items/docs", string(body), headers)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200: %v", status, got)
			}

			docs, ok := got["Documents"].([]any)
			if !ok || len(docs) != 0 {
				t.Errorf("Documents = %v, want an empty list", got["Documents"])
			}

			if got["_count"] != float64(0) {
				t.Errorf("_count = %v, want 0", got["_count"])
			}
		})
	}
}

// TestSDKQueryWithoutRowsReceivesAnEmptyList runs queries without rows through
// azcosmos, one for each paging path, and checks the answer it got. The Go SDK
// reads null and [] as the same page without items, so the item count alone
// does not tell them apart.
func TestSDKQueryWithoutRowsReceivesAnEmptyList(t *testing.T) {
	ctx := context.Background()
	cc := newRawCosmos(t).container(ctx, t)
	createDoc(ctx, t, cc, "a", map[string]any{"id": "1", "pk": "a", "n": 5})

	tests := []struct {
		name  string
		query string
	}{
		{name: "document paged", query: "SELECT * FROM c WHERE c.id = 'nope'"},
		{name: "offset paged", query: "SELECT * FROM c WHERE c.id = 'nope' ORDER BY c.n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := cc.NewQueryItemsPager(tt.query, azcosmos.NewPartitionKeyString("a"), nil).NextPage(ctx)
			if err != nil {
				t.Fatal(err)
			}

			body, err := runtime.Payload(page.RawResponse)
			if err != nil {
				t.Fatal(err)
			}

			var got map[string]json.RawMessage
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}

			if string(got["Documents"]) != "[]" {
				t.Errorf("Documents = %s, want []", got["Documents"])
			}
		})
	}
}
