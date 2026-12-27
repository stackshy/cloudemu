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

func fieldFilterClause(op, value string) string {
	return `"where":{"fieldFilter":{"field":{"fieldPath":"v"},"op":"` + op + `","value":` + value + `}}`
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

// TestFiltersMatchEveryValueType asserts that each filter operator compares
// values of every type, and that a range only matches values of its own type.
func TestFiltersMatchEveryValueType(t *testing.T) {
	ts := newParityServer(t)
	ids := seedTypedValues(t, ts)

	for i, tv := range typedValues[1:] { // null has its own rules
		id := ids[i+1]
		list := `{"arrayValue":{"values":[` + tv.value + `]}}`
		others := slices.DeleteFunc(slices.Clone(ids[1:]), func(s string) bool { return s == id })

		for op, want := range map[string][]string{
			"EQUAL": {id}, "NOT_EQUAL": others,
			"LESS_THAN": nil, "LESS_THAN_OR_EQUAL": {id}, "GREATER_THAN": nil, "GREATER_THAN_OR_EQUAL": {id},
		} {
			if got := restQueryIDs(t, ts, "types", fieldFilterClause(op, tv.value)); !slices.Equal(got, want) {
				t.Errorf("%s %s = %v, want %v", op, tv.value, got, want)
			}
		}

		if id == "arr" { // an array cannot hold an array
			continue
		}

		if got := restQueryIDs(t, ts, "types", fieldFilterClause("IN", list)); !slices.Equal(got, []string{id}) {
			t.Errorf("IN %s = %v, want [%s]", list, got, id)
		}

		if got := restQueryIDs(t, ts, "types", fieldFilterClause("NOT_IN", list)); !slices.Equal(got, others) {
			t.Errorf("NOT_IN %s = %v, want %v", list, got, others)
		}

		seedValue(t, ts, "lists", id, list)

		for op, value := range map[string]string{"ARRAY_CONTAINS": tv.value, "ARRAY_CONTAINS_ANY": list} {
			if got := restQueryIDs(t, ts, "lists", fieldFilterClause(op, value)); !slices.Equal(got, []string{id}) {
				t.Errorf("%s %s = %v, want [%s]", op, value, got, id)
			}
		}
	}

	later := fieldFilterClause("LESS_THAN", `{"timestampValue":"2026-06-01T02:00:00.5+01:00"}`)
	if got := restQueryIDs(t, ts, "types", later); !slices.Equal(got, []string{"time"}) {
		t.Errorf("LESS_THAN a later timestamp = %v, want [time]", got)
	}
}

// TestFiltersCompareExactIntegers asserts that integers a double cannot tell
// apart stay different, and that an integer still equals the same double.
func TestFiltersCompareExactIntegers(t *testing.T) {
	const big, bigger = `{"integerValue":"9007199254740992"}`, `{"integerValue":"9007199254740993"}`

	ts := newParityServer(t)
	seedValue(t, ts, "big", "z", big)
	seedValue(t, ts, "big", "a", bigger)

	for _, tc := range []struct {
		clause string
		want   []string
	}{
		{fieldFilterClause("EQUAL", big), []string{"z"}},
		{fieldFilterClause("EQUAL", `{"doubleValue":9007199254740992}`), []string{"z"}},
		{fieldFilterClause("NOT_EQUAL", big), []string{"a"}},
		{fieldFilterClause("LESS_THAN", bigger), []string{"z"}},
		{fieldFilterClause("GREATER_THAN", big), []string{"a"}},
		{fieldFilterClause("IN", `{"arrayValue":{"values":[`+bigger+`]}}`), []string{"a"}},
		{`"orderBy":[{"field":{"fieldPath":"v"}}]`, []string{"z", "a"}},
	} {
		if got := restQueryIDs(t, ts, "big", tc.clause); !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.clause, got, tc.want)
		}
	}
}
