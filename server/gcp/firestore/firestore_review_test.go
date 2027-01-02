package firestore_test

import (
	"net/http"
	"strings"
	"testing"
)

func docRef(path string) string {
	return `{"referenceValue":"projects/par/databases/(default)/documents/` + path + `"}`
}

func TestReviewNamesMustMatchRequestDatabase(t *testing.T) {
	ts := newParityServer(t)

	for _, other := range []string{"projects/par/databases/ghost2", "projects/else/databases/(default)"} {
		name := other + "/documents/c/x"

		for path, body := range map[string]string{
			":commit":     `{"writes":[{"update":{"name":"` + name + `"}}]}`,
			":batchWrite": `{"writes":[{"delete":"` + name + `"}]}`,
			":batchGet":   `{"documents":["` + name + `"]}`,
			":runQuery": `{"structuredQuery":{"from":[{"collectionId":"c"}],"where":{"fieldFilter":{"field":` +
				`{"fieldPath":"__name__"},"op":"EQUAL","value":{"referenceValue":"` + name + `"}}}}}`,
		} {
			expectREST(t, ts, http.MethodPost, parityDocs+path, body, http.StatusBadRequest, "does not belong to database")
		}
	}

	expectREST(t, ts, http.MethodPatch, parityDocs+"/c/x", `{"name":"projects/else/databases/(default)/documents/c/x"}`,
		http.StatusBadRequest, "does not belong")
}

func TestReviewQuerySemantics(t *testing.T) {
	ts := newParityServer(t)

	for _, doc := range []struct{ path, i, j string }{
		{"a0/p/items/same", "2", "1"},
		{"a1/p/items/same", "1", "1"},
		{"a2/p/items/other", "3", "2"},
	} {
		expectREST(t, ts, http.MethodPatch, parityDocs+"/"+doc.path,
			`{"fields":{"i":{"integerValue":"`+doc.i+`"},"j":{"integerValue":"`+doc.j+`"}}}`, http.StatusOK, "")
	}

	query := func(clause string) string {
		code, out := rest(t, ts, http.MethodPost, parityDocs+":runQuery",
			`{"structuredQuery":{"from":[{"collectionId":"items","allDescendants":true}],`+clause+`}}`)
		if code != http.StatusOK {
			t.Errorf("runQuery %s = %d %s", clause, code, out)
		}

		var got []string

		for _, part := range strings.Split(out, `/documents/`)[1:] {
			got = append(got, part[:2])
		}

		return strings.Join(got, " ")
	}

	byName := func(op string) string {
		return `"where":{"fieldFilter":{"field":{"fieldPath":"__name__"},"op":"` + op + `","value":` + docRef("a1/p/items/same") + `}}`
	}
	above := `"where":{"fieldFilter":{"field":{"fieldPath":"i"},"op":"GREATER_THAN","value":{"integerValue":"0"}}},` +
		`"orderBy":[{"field":{"fieldPath":"j"}}]`

	for q, want := range map[string]string{
		byName("EQUAL"):        "a1",
		byName("LESS_THAN"):    "a0",
		byName("GREATER_THAN"): "a2",
		above:                  "a0 a1 a2",
		above + `,"startAt":{"values":[{"integerValue":"1"},` + docRef("a0/p/items/same") + `]}`: "a1 a2",
	} {
		if got := query(q); got != want {
			t.Errorf("query %s = %q, want %q", q, got, want)
		}
	}
}

func TestReviewValueAndLimitValidation(t *testing.T) {
	ts := newParityServer(t)

	for _, v := range []string{`{"integerValue":"abc"}`, `{"bytesValue":"!!!"}`, `{"timestampValue":"yesterday"}`} {
		expectREST(t, ts, http.MethodPatch, parityDocs+"/c/v", `{"fields":{"a":`+v+`}}`,
			http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	in := func(field string) string {
		return `{"fieldFilter":{"field":{"fieldPath":"` + field + `"},"op":"IN","value":{"arrayValue":{"values":[` +
			strings.TrimSuffix(strings.Repeat(`{"integerValue":"1"},`, 10), ",") + `]}}}}`
	}
	body := `{"structuredQuery":{"from":[{"collectionId":"c"}],"where":{"compositeFilter":{"op":"AND","filters":[` +
		in("a") + "," + in("b") + `]}}}}`

	expectREST(t, ts, http.MethodPost, parityDocs+":runQuery", body, http.StatusBadRequest, "disjunctions")
}

func TestReviewDeletedDatabaseForgetsIndexes(t *testing.T) {
	ts := newParityServer(t)
	db := "/v1/projects/par/databases/gone"

	expectREST(t, ts, http.MethodPost, "/v1/projects/par/databases?databaseId=gone",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodPost, db+"/collectionGroups/c/indexes",
		`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"ASCENDING"}]}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodPatch, db+"/collectionGroups/c/fields/ts", `{"ttlConfig":{}}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodDelete, db, "", http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodPost, "/v1/projects/par/databases?databaseId=gone",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)

	if out := expectREST(t, ts, http.MethodGet, db+"/collectionGroups/c/indexes", "", http.StatusOK, ""); strings.Contains(out, "indexes/") {
		t.Errorf("indexes survived database deletion: %s", out)
	}

	if out := expectREST(t, ts, http.MethodGet, db+"/collectionGroups/c/fields/ts", "", http.StatusOK, ""); strings.Contains(out, "ttlConfig") {
		t.Errorf("field config survived database deletion: %s", out)
	}
}
