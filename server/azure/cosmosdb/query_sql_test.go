package cosmosdb_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runRawQuery(ctx context.Context, t *testing.T, cc *azcosmos.ContainerClient, query string, opts *azcosmos.QueryOptions) []any {
	t.Helper()

	var rows []any

	pager := cc.NewQueryItemsPager(query, azcosmos.NewPartitionKey(), opts)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err, query)

		for _, raw := range page.Items {
			var v any
			require.NoError(t, json.Unmarshal(raw, &v), query)
			rows = append(rows, v)
		}
	}

	return rows
}

// TestSDKCosmosIssue2508Queries runs every query from #2508 through the real
// azcosmos SDK against the CloudEmu Azure server.
func TestSDKCosmosIssue2508Queries(t *testing.T) {
	ctx := context.Background()
	env := newCosmosEnv(t)
	cc := env.container(ctx, t, "sqldb", "items")

	createDoc(ctx, t, cc, "a", map[string]any{"id": "1", "pk": "a", "name": "Bob", "n": float64(5), "tags": []any{"x"}})

	cases := []struct {
		query string
		want  []any
	}{
		{"SELECT c.pk, COUNT(1) AS cnt FROM c GROUP BY c.pk", []any{map[string]any{"pk": "a", "cnt": float64(1)}}},
		{"SELECT VALUE t FROM c JOIN t IN c.tags", []any{"x"}},
		{"SELECT c.id FROM c WHERE EXISTS(SELECT VALUE t FROM t IN c.tags WHERE t='x')", []any{map[string]any{"id": "1"}}},
		{"SELECT c.n * 2 AS d FROM c", []any{map[string]any{"d": float64(10)}}},
		{"SELECT VALUE {'a':c.id} FROM c", []any{map[string]any{"a": "1"}}},
		{"SELECT * FROM c WHERE c.name LIKE 'B%'", nil}, // verified by id below
		{"SELECT COUNT(1) AS a, SUM(c.n) AS b FROM c", []any{map[string]any{"a": float64(1), "b": float64(5)}}},
		{"SELECT VALUE ARRAY_LENGTH(c.tags) FROM c", []any{float64(1)}},
		{"SELECT VALUE CONCAT(c.name,'!') FROM c", []any{"Bob!"}},
		{"SELECT c.id FROM c WHERE ARRAY_CONTAINS([5,7], c.n)", []any{map[string]any{"id": "1"}}},
	}

	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			got := runRawQuery(ctx, t, cc, tc.query, nil)
			if tc.want == nil {
				require.Len(t, got, 1)
				doc, ok := got[0].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, "1", doc["id"])

				return
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

// TestSDKCosmosGroupByPagingAndErrors checks offset continuation across grouped
// rows, partition scoping on JOIN, and HTTP 400 on invalid aggregate mixing.
func TestSDKCosmosGroupByPagingAndErrors(t *testing.T) {
	ctx := context.Background()
	env := newCosmosEnv(t)
	cc := env.container(ctx, t, "sqldb2", "items")

	createDoc(ctx, t, cc, "a", map[string]any{"id": "1", "pk": "a", "n": float64(2), "tags": []any{"t1", "t2"}})
	createDoc(ctx, t, cc, "b", map[string]any{"id": "2", "pk": "b", "n": float64(7), "tags": []any{"t3"}})
	createDoc(ctx, t, cc, "b", map[string]any{"id": "3", "pk": "b", "n": float64(3), "tags": []any{"t4"}})

	// GROUP BY returns all groups in a single page with no continuation token.
	groupPager := cc.NewQueryItemsPager(
		"SELECT c.pk, COUNT(1) AS cnt, SUM(c.n) AS total FROM c GROUP BY c.pk",
		azcosmos.NewPartitionKey(),
		&azcosmos.QueryOptions{PageSizeHint: 1})
	groupPage, err := groupPager.NextPage(ctx)
	require.NoError(t, err)
	assert.Nil(t, groupPage.ContinuationToken)
	assert.False(t, groupPager.More())

	var got []any
	for _, raw := range groupPage.Items {
		var v any
		require.NoError(t, json.Unmarshal(raw, &v))
		got = append(got, v)
	}

	assert.ElementsMatch(t, []any{
		map[string]any{"pk": "a", "cnt": float64(1), "total": float64(2)},
		map[string]any{"pk": "b", "cnt": float64(2), "total": float64(10)},
	}, got)

	// JOIN supports resumable continuation paging across pages.
	joined := runRawQuery(ctx, t, cc,
		"SELECT VALUE t FROM c JOIN t IN c.tags ORDER BY t ASC",
		&azcosmos.QueryOptions{PageSizeHint: 2})
	assert.Equal(t, []any{"t1", "t2", "t3", "t4"}, joined)

	// Partition-scoped JOIN returns only tags from partition "a".
	var scoped []any

	pager := cc.NewQueryItemsPager("SELECT VALUE t FROM c JOIN t IN c.tags", azcosmos.NewPartitionKeyString("a"), nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)

		for _, raw := range page.Items {
			var v any
			require.NoError(t, json.Unmarshal(raw, &v))
			scoped = append(scoped, v)
		}
	}

	assert.Equal(t, []any{"t1", "t2"}, scoped)

	for _, query := range []string{
		"SELECT c.id FROM c WHERE NOT IS_DEFINED(name)",
		"SELECT c.pk, COUNT(1) AS n FROM c GROUP BY c.pk ORDER BY COUNT(1)",
	} {
		pager := cc.NewQueryItemsPager(query, azcosmos.NewPartitionKey(), nil)
		_, queryErr := pager.NextPage(ctx)
		var badRequest *azcore.ResponseError
		require.ErrorAs(t, queryErr, &badRequest)
		assert.Equal(t, http.StatusBadRequest, badRequest.StatusCode)
	}

	// Mixing an ungrouped field with an aggregate without GROUP BY fails with 400 BadRequest.
	badPager := cc.NewQueryItemsPager("SELECT c.pk, COUNT(1) FROM c", azcosmos.NewPartitionKey(), nil)
	_, err = badPager.NextPage(ctx)
	require.Error(t, err)

	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, http.StatusBadRequest, respErr.StatusCode)
	assert.Contains(t, respErr.Error(), `"code": "BadRequest"`)
	assert.Contains(t, respErr.Error(), "GROUP BY")
}
