package firestore_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	gcpfirestore "cloud.google.com/go/firestore"
)

// pageAll walks a query two documents at a time with the given cursor method
// and returns the ids in the order seen.
func pageAll(t *testing.T, q gcpfirestore.Query) string {
	t.Helper()

	var ids []string

	page := q.Limit(2)

	for range 10 {
		docs, err := page.Documents(context.Background()).GetAll()
		if err != nil {
			t.Fatalf("page: %v", err)
		}

		if len(docs) == 0 {
			return strings.Join(ids, " ")
		}

		for _, d := range docs {
			ids = append(ids, d.Ref.ID)
		}

		page = q.Limit(2).StartAfter(docs[len(docs)-1])
	}

	return "no end: " + strings.Join(ids, " ")
}

func readIDs(t *testing.T, q gcpfirestore.Query) string {
	t.Helper()

	ids, err := queryIDs(t, q)
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	return strings.Join(ids, " ")
}

func TestPaginationMatchesFullQuery(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	client := newRESTClientForProject(t, ts, "par")
	coll := client.Collection("page")

	// Ties on a, so the document name (or an implicit inequality order) decides.
	for id, v := range map[string][3]int{
		"d0": {2, 5, 1}, "d1": {1, 6, 2}, "d2": {1, 3, 3}, "d3": {3, 2, 4},
		"d4": {3, 4, 5}, "d5": {2, 7, 1}, "d6": {3, 9, 2},
	} {
		if _, err := coll.Doc(id).Set(ctx, map[string]any{"a": v[0], "b": v[1], "c": v[2]}); err != nil {
			t.Fatalf("Set: %v", err)
		}
	}

	asc, desc := gcpfirestore.Asc, gcpfirestore.Desc
	one := coll.Where("b", ">", 1)
	two := one.Where("c", ">", 0)

	for name, q := range map[string]gcpfirestore.Query{
		"asc":               one.OrderBy("a", asc),
		"desc":              one.OrderBy("a", desc),
		"implicit":          one,
		"implicit two":      two,
		"asc two":           two.OrderBy("a", asc),
		"desc two":          two.OrderBy("a", desc),
		"explicit name":     one.OrderBy("a", asc).OrderBy(gcpfirestore.DocumentID, asc),
		"all explicit":      two.OrderBy("a", desc).OrderBy("b", asc),
		"name only asc":     one.OrderBy(gcpfirestore.DocumentID, asc),
		"name only desc":    one.OrderBy(gcpfirestore.DocumentID, desc),
		"inequality on doc": coll.Where(gcpfirestore.DocumentID, ">", coll.Doc("d0")).Where("b", ">", 1).OrderBy("a", asc),
	} {
		full := readIDs(t, q)
		if got := pageAll(t, q); got != full {
			t.Errorf("%s: paged %q, full %q", name, got, full)
		}

		docs, err := q.Documents(ctx).GetAll()
		if err != nil || len(docs) < 4 {
			t.Fatalf("%s: %d docs, %v", name, len(docs), err)
		}

		parts := strings.Fields(full)

		if got, want := readIDs(t, q.StartAt(docs[2])), strings.Join(parts[2:], " "); got != want {
			t.Errorf("%s: StartAt = %q, want %q", name, got, want)
		}

		if got, want := readIDs(t, q.EndBefore(docs[3])), strings.Join(parts[:3], " "); got != want {
			t.Errorf("%s: EndBefore = %q, want %q", name, got, want)
		}
	}

	if got := readIDs(t, one.OrderBy("a", asc)); got != "d1 d2 d0 d5 d3 d4 d6" {
		t.Errorf("full order = %q", got)
	}

	if got := readIDs(t, one.OrderBy(gcpfirestore.DocumentID, asc)); got != "d0 d1 d2 d3 d4 d5 d6" {
		t.Errorf("name order = %q", got)
	}
}

// Paging must not skip or repeat documents when the cursor document is deleted
// or its filtered field changes before the next page is read.
func TestPaginationSurvivesChangedCursorDocument(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	client := newRESTClientForProject(t, ts, "par")

	for name, change := range map[string]func(*gcpfirestore.DocumentRef) error{
		"delete": func(ref *gcpfirestore.DocumentRef) error {
			_, err := ref.Delete(ctx)
			return err
		},
		"update": func(ref *gcpfirestore.DocumentRef) error {
			_, err := ref.Update(ctx, []gcpfirestore.Update{{Path: "b", Value: 100}})
			return err
		},
	} {
		coll := client.Collection("page-" + name)

		for id, v := range map[string][2]int{
			"d0": {2, 5}, "d1": {1, 6}, "d2": {1, 3}, "d3": {3, 2}, "d4": {3, 4}, "d5": {2, 7}, "d6": {3, 9},
		} {
			if _, err := coll.Doc(id).Set(ctx, map[string]any{"a": v[0], "b": v[1]}); err != nil {
				t.Fatalf("Set: %v", err)
			}
		}

		q := coll.Where("b", ">", 1).OrderBy("a", gcpfirestore.Asc)
		page := q.Limit(2)

		var ids []string

		for range 10 {
			docs, err := page.Documents(ctx).GetAll()
			if err != nil {
				t.Fatalf("%s: page: %v", name, err)
			}

			if len(docs) == 0 {
				break
			}

			for _, d := range docs {
				ids = append(ids, d.Ref.ID)
			}

			last := docs[len(docs)-1]
			page = q.Limit(2).StartAfter(last)

			if err := change(last.Ref); err != nil {
				t.Fatalf("%s: change: %v", name, err)
			}
		}

		if got := strings.Join(ids, " "); got != "d1 d2 d0 d5 d3 d4 d6" {
			t.Errorf("%s between pages: paged %q", name, got)
		}
	}
}

func TestPaginationManualRESTCursor(t *testing.T) {
	ts := newParityServer(t)

	for id, b := range map[string]string{"x": "3", "y": "2", "z": "1"} {
		expectREST(t, ts, http.MethodPatch, parityDocs+"/m/"+id,
			`{"fields":{"a":{"integerValue":"1"},"b":{"integerValue":"`+b+`"}}}`, http.StatusOK, "")
	}

	query := `{"structuredQuery":{"from":[{"collectionId":"m"}],"where":{"fieldFilter":{"field":{"fieldPath":"b"},` +
		`"op":"GREATER_THAN","value":{"integerValue":"0"}}},"orderBy":[{"field":{"fieldPath":"a"}},` +
		`{"field":{"fieldPath":"__name__"}}],"startAt":{"values":[{"integerValue":"1"},` + docRef("m/y") + `]}}}`

	// Ordered (a, __name__): x y z, so after y comes only z.
	out := expectREST(t, ts, http.MethodPost, parityDocs+":runQuery", query, http.StatusOK, "documents/m/z")
	if strings.Contains(out, "documents/m/x") || strings.Contains(out, "documents/m/y") {
		t.Errorf("manual cursor returned earlier documents: %s", out)
	}
}
