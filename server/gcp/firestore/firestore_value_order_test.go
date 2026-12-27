package firestore_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const parityName = "projects/par/databases/(default)/documents/"

// typedValues holds one wire value of every type under its document id, in
// Firestore's value type order.
var typedValues = []struct{ id, value string }{
	{"null", `{"nullValue":null}`},
	{"bool", `{"booleanValue":true}`},
	{"num", `{"integerValue":"5"}`},
	{"time", `{"timestampValue":"2026-06-01T00:00:00Z"}`},
	{"str", `{"stringValue":"a"}`},
	{"bytes", `{"bytesValue":"AAEC"}`},
	{"ref", `{"referenceValue":"` + parityName + `other/r1"}`},
	{"geo", `{"geoPointValue":{"latitude":1,"longitude":2}}`},
	{"arr", `{"arrayValue":{"values":[{"integerValue":"1"},{"nullValue":null}]}}`},
	{"vec", `{"mapValue":{"fields":{"__type__":{"stringValue":"__vector__"},"value":{"arrayValue":{"values":[{"doubleValue":1}]}}}}}`},
	{"map", `{"mapValue":{"fields":{"k":{"timestampValue":"2026-06-01T00:00:00Z"}}}}`},
}

// seedValue stores a document of collection coll with the value in field v.
func seedValue(t *testing.T, ts *httptest.Server, coll, id, value string) {
	t.Helper()
	expectREST(t, ts, http.MethodPost, parityDocs+"/"+coll+"?documentId="+id, `{"fields":{"v":`+value+`}}`, http.StatusOK, id)
}

// restQueryIDs runs a query on coll with the extra clauses and returns the ids of
// the matching documents in order.
func restQueryIDs(t *testing.T, ts *httptest.Server, coll, clauses string) []string {
	t.Helper()

	out := expectREST(t, ts, http.MethodPost, parityDocs+":runQuery",
		`{"structuredQuery":{"from":[{"collectionId":"`+coll+`"}],`+clauses+`}}`, http.StatusOK, "readTime")

	var entries []struct{ Document struct{ Name string } }
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}

	var ids []string

	for _, e := range entries {
		if name := e.Document.Name; name != "" {
			ids = append(ids, name[strings.LastIndex(name, "/")+1:])
		}
	}

	return ids
}

func seedTypedValues(t *testing.T, ts *httptest.Server) []string {
	t.Helper()

	ids := make([]string, 0, len(typedValues))

	for _, tv := range slices.Backward(typedValues) { // stored in reverse, so the order is the query's own
		seedValue(t, ts, "types", tv.id, tv.value)
	}

	for _, tv := range typedValues {
		ids = append(ids, tv.id)
	}

	return ids
}

// TestOrderByMixedTypes asserts that orderBy and cursors follow Firestore's
// value type order.
func TestOrderByMixedTypes(t *testing.T) {
	ts := newParityServer(t)
	want := seedTypedValues(t, ts)
	orderBy := func(dir string) string { return `"orderBy":[{"field":{"fieldPath":"v"},"direction":"` + dir + `"}]` }

	if got := restQueryIDs(t, ts, "types", orderBy("ASCENDING")); !slices.Equal(got, want) {
		t.Errorf("ascending = %v, want %v", got, want)
	}

	cursor := `,"startAt":{"values":[{"timestampValue":"2026-06-01T00:00:00Z"}],"before":true}`
	if got := restQueryIDs(t, ts, "types", orderBy("ASCENDING")+cursor); !slices.Equal(got, want[3:]) {
		t.Errorf("startAt a timestamp = %v, want %v", got, want[3:])
	}

	slices.Reverse(want)

	if got := restQueryIDs(t, ts, "types", orderBy("DESCENDING")); !slices.Equal(got, want) {
		t.Errorf("descending = %v, want %v", got, want)
	}
}
