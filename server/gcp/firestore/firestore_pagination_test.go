package firestore_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/api/iterator"
)

// TestFirestoreListDocumentsPagesFully proves a large collection lists every
// document rather than silently truncating at the driver's default limit (GCP
// audit finding: 150-doc collection stops at 100). Both the ListDocuments path
// (DocumentRefs) and the RunQuery path (Documents) must return all 150.
func TestFirestoreListDocumentsPagesFully(t *testing.T) {
	ctx, client, _ := newDBClient(t, "big")

	coll := client.Collection("big")

	const n = 150

	for i := 0; i < n; i++ {
		if _, err := coll.Doc(fmt.Sprintf("d-%03d", i)).Set(ctx, map[string]any{"i": i}); err != nil {
			t.Fatalf("Set %d: %v", i, err)
		}
	}

	// DocumentRefs uses the ListDocuments RPC (GET .../{collection}).
	refs := 0
	it := coll.DocumentRefs(ctx)

	for {
		_, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("DocumentRefs.Next: %v", err)
		}

		refs++
	}

	if refs != n {
		t.Errorf("DocumentRefs listed %d, want %d", refs, n)
	}

	// Documents uses RunQuery; it must also return the full set.
	docs := dbCollectAll(t, coll.Documents(ctx))
	if len(docs) != n {
		t.Errorf("Documents listed %d, want %d", len(docs), n)
	}
}

// TestFirestoreListCollectionIds proves client.Collections enumerates the
// lazily-created collection ids (GCP audit finding: listCollectionIds returned
// 501).
func TestFirestoreListCollectionIds(t *testing.T) {
	ctx, client, _ := newDBClient(t)

	if _, err := client.Collection("users").Doc("u1").Set(ctx, map[string]any{"n": 1}); err != nil {
		t.Fatalf("Set users: %v", err)
	}

	if _, err := client.Collection("orders").Doc("o1").Set(ctx, map[string]any{"n": 1}); err != nil {
		t.Fatalf("Set orders: %v", err)
	}

	seen := map[string]bool{}
	it := client.Collections(ctx)

	for {
		cref, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("Collections.Next: %v", err)
		}

		seen[cref.ID] = true
	}

	if !seen["users"] || !seen["orders"] {
		t.Errorf("collection ids = %v, want users and orders", seen)
	}
}

// TestFirestorePageSizeValidation asserts that every paged data-plane method
// refuses a pageSize that is negative or not an int32, and that zero still means
// the default page.
func TestFirestorePageSizeValidation(t *testing.T) {
	ts := newParityServer(t)

	for _, id := range []string{"a", "b"} {
		expectREST(t, ts, http.MethodPatch, parityDocs+"/pg/"+id, `{}`, http.StatusOK, "")
	}

	for _, size := range []string{"-5", "abc", "1.5", "2147483648"} {
		for _, coll := range []string{"/pg", "/never-written"} {
			out := expectREST(t, ts, http.MethodGet, parityDocs+coll+"?pageSize="+size, "",
				http.StatusBadRequest, "pageSize")
			if !strings.Contains(out, "INVALID_ARGUMENT") || !strings.Contains(out, size) {
				t.Errorf("list pageSize=%s error = %s, want INVALID_ARGUMENT naming the value", size, out)
			}
		}
	}

	partition := func(size string) string {
		return `{"structuredQuery":{"from":[{"collectionId":"pg","allDescendants":true}]},"partitionCount":"2","pageSize":` + size + `}`
	}

	for _, size := range []string{"-5", "2147483648"} {
		expectREST(t, ts, http.MethodPost, parityDocs+":listCollectionIds", `{"pageSize":`+size+`}`,
			http.StatusBadRequest, "pageSize")
		expectREST(t, ts, http.MethodPost, parityDocs+":partitionQuery", partition(size), http.StatusBadRequest, "pageSize")
	}

	for _, size := range []string{"", "0", "2"} {
		out := expectREST(t, ts, http.MethodGet, parityDocs+"/pg?pageSize="+size, "", http.StatusOK, "/pg/b")
		if !strings.Contains(out, "/pg/a") {
			t.Errorf("list pageSize=%q = %s, want both documents", size, out)
		}
	}

	expectREST(t, ts, http.MethodGet, parityDocs+"/pg?pageSize=1", "", http.StatusOK, "nextPageToken")
	expectREST(t, ts, http.MethodPost, parityDocs+":listCollectionIds", `{"pageSize":0}`, http.StatusOK, `"pg"`)
	expectREST(t, ts, http.MethodPost, parityDocs+":partitionQuery", partition("1"), http.StatusOK, "partitions")
}
