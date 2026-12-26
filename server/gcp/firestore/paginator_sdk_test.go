package firestore_test

import (
	"fmt"
	"testing"

	gcpfirestore "cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// TestQueryScanPaginators walks a collection with the ListDocuments iterator
// of the Firestore client, two documents a page. The change after the first
// page deletes a document of that page, and the walk goes on right after the
// page.
func TestQueryScanPaginators(t *testing.T) {
	ctx, client, _ := newDBClient(t)
	coll := client.Collection("cities")

	for i := range 7 {
		if _, err := coll.Doc(fmt.Sprintf("d-%d", i)).Set(ctx, map[string]any{"i": i}); err != nil {
			t.Fatal(err)
		}
	}

	newPager := func() drivertest.Pager {
		return drivertest.TokenPager(func(token *string) ([]string, *string, error) {
			var (
				refs  []*gcpfirestore.DocumentRef
				start string
			)

			if token != nil {
				start = *token
			}

			next, err := iterator.NewPager(coll.DocumentRefs(ctx), 2, start).NextPage(&refs)
			if err != nil {
				return nil, nil, err
			}

			ids := make([]string, 0, len(refs))
			for _, r := range refs {
				ids = append(ids, r.ID)
			}

			return ids, &next, nil
		})
	}

	drivertest.CheckKeyedPages(t, newPager, func(first []string) {
		if _, err := coll.Doc(first[0]).Delete(ctx); err != nil {
			t.Fatal(err)
		}
	})

	if _, err := iterator.NewPager(coll.DocumentRefs(ctx), 2, "not-a-token").NextPage(new([]*gcpfirestore.DocumentRef)); err == nil {
		t.Error("a page token the emulator never issued was accepted")
	}
}
