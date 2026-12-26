package cosmosdb_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// TestQueryScanPaginators walks a container with the azcosmos query pager,
// two items a page: one partition, the whole container, and a WHERE clause
// that skips every other document. The change after the first page deletes a
// document of that page, and the walk goes on right after the page.
func TestQueryScanPaginators(t *testing.T) {
	tests := []struct {
		name, query string
		pk          azcosmos.PartitionKey
		want        int
	}{
		{"partition", "SELECT * FROM c", azcosmos.NewPartitionKeyString("a"), 8},
		{"container", "SELECT * FROM c", azcosmos.NewPartitionKey(), 16},
		{"filter", "SELECT c.id FROM c WHERE c.even = true", azcosmos.NewPartitionKey(), 8},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			cc := newCosmosEnv(t).container(ctx, t, "db", "docs")

			for i := range 8 {
				for _, pk := range []string{"a", "b"} {
					createDoc(ctx, t, cc, pk, map[string]any{"id": fmt.Sprintf("%s-%d", pk, i), "pk": pk, "even": i%2 == 0})
				}
			}

			pages := 0
			newPager := func() drivertest.Pager { return cosmosPager(ctx, cc, tt.query, tt.pk, &pages) }

			got := 0

			for p := newPager(); p.More(); {
				ids, err := p.Next()
				if err != nil {
					t.Fatal(err)
				}

				got += len(ids)
			}

			// A full last page has no continuation, so no empty page follows it.
			if got != tt.want || pages != tt.want/2 {
				t.Fatalf("got %d documents on %d pages, want %d on %d", got, pages, tt.want, tt.want/2)
			}

			drivertest.CheckKeyedPages(t, newPager, func(first []string) {
				id := first[0]
				if _, err := cc.DeleteItem(ctx, azcosmos.NewPartitionKeyString(id[:1]), id, nil); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

// TestQueryBadContinuation sends a continuation token the emulator never
// issued.
func TestQueryBadContinuation(t *testing.T) {
	ctx := context.Background()
	cc := newCosmosEnv(t).container(ctx, t, "db", "docs")
	token := "not a token"

	_, err := cc.NewQueryItemsPager("SELECT * FROM c", azcosmos.NewPartitionKey(), &azcosmos.QueryOptions{ContinuationToken: &token}).NextPage(ctx)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("got %v, want a 400", err)
	}
}

// cosmosPager adapts an azcosmos query pager and counts its pages.
func cosmosPager(ctx context.Context, cc *azcosmos.ContainerClient, query string, pk azcosmos.PartitionKey, pages *int) drivertest.Pager {
	p := cc.NewQueryItemsPager(query, pk, &azcosmos.QueryOptions{PageSizeHint: 2})

	return drivertest.Pager{More: p.More, Next: func() ([]string, error) {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		*pages++

		ids := make([]string, 0, len(page.Items))

		for _, raw := range page.Items {
			var doc struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				return nil, err
			}

			ids = append(ids, doc.ID)
		}

		return ids, nil
	}}
}
