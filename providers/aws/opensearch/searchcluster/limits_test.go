package searchcluster

import (
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// A name that no mapping looked at is stored. It must not stop a restore once a
// later mapping covers its object.
func TestRestoreUncheckedNames(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"dynamic":false}}`)

	const doc = `{"o":{"":1,".a":2,"b.":3,"x":4}}`
	put(t, c, "i", "1", doc)

	if err := c.PutMapping("i", []byte(`{"properties":{"o":{"properties":{"x":{"type":"long"}}}}}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	back, _ := newTestCluster(t)
	if err := back.Restore(raw); err != nil {
		t.Fatal(err)
	}

	if got := source(t, back, "1"); got != doc {
		t.Errorf("restored source = %s, want %s", got, doc)
	}

	put(t, back, "i", "2", `{"o":{"x":4}}`)
	wantIDs(t, back, `{"term":{"o.x":4}}`, "2")
	refuse(t, back, `{"o":{"":1}}`, "mapper_parsing_exception", "field name [] is not valid")
}

func TestRestoreNullIndex(t *testing.T) {
	c, _ := newTestCluster(t)
	if err := c.Restore(json.RawMessage(`{"uuid":"u","indexes":[null]}`)); err == nil {
		t.Error("a null index was restored")
	}
}

func TestScoreFloats(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{"t":"a"}`)

	if got := searchIDs(t, c, `{"query":{"match_all":{"boost":0.7}},"min_score":0.7}`); len(got) != 1 {
		t.Errorf("min_score equal to the score = %v", got)
	}

	for _, boost := range []string{`1e100`, `"NaN"`, `"Infinity"`} {
		_, err := c.Search("i", []byte(`{"query":{"match_all":{"boost":`+boost+`}}}`), ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, "parsing_exception")
	}

	_, err := c.Search("i", []byte(`{"query":{"bool":{"boost":3e38,"must":{"match_all":{"boost":3e38}}}}}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
}

func TestLongPhrase(t *testing.T) {
	c, _ := newTestCluster(t)
	phrase := strings.TrimSpace(strings.Repeat("a b ", 600))
	put(t, c, "i", "1", `{"t":"x `+phrase+`"}`)

	wantIDs(t, c, `{"match_phrase":{"t":"`+phrase+`"}}`, "1")

	_, err := c.Search("i", []byte(`{"query":{"match":{"t":"`+phrase+`"}}}`), ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, "query_shard_exception")
}

func TestExistsWithoutIndexOrDocValues(t *testing.T) {
	for _, tt := range []struct{ def, value, want string }{
		{`"type":"keyword","index":false,"doc_values":false`, `1`, ""},
		{`"type":"keyword","index":false,"doc_values":false,"store":true`, `1`, "1"},
		{`"type":"keyword","index":false`, `1`, "1"},
		{`"type":"keyword","doc_values":false`, `1`, "1"},
		{`"type":"long","index":false,"doc_values":false`, `1`, ""},
		{`"type":"long","index":false,"doc_values":false,"store":true`, `1`, "1"},
		{`"type":"date","index":false,"doc_values":false`, `1`, ""},
		{`"type":"boolean","index":false,"doc_values":false`, `true`, "1"},
		{`"type":"text","index":false`, `"a"`, ""},
		{`"type":"text","index":false,"store":true,"norms":false`, `"a"`, "1"},
	} {
		c, _ := newTestCluster(t)
		mustIndex(t, c, "i", `{"mappings":{"properties":{"f":{`+tt.def+`}}}}`)
		put(t, c, "i", "1", `{"f":`+tt.value+`}`)

		if got := strings.Join(searchIDs(t, c, `{"query":{"exists":{"field":"f"}}}`), " "); got != tt.want {
			t.Errorf("%s: exists = %q, want %q", tt.def, got, tt.want)
		}

		res, err := c.DeleteByQuery("i", []byte(`{"query":{"exists":{"field":"f"}}}`), nil, ResolveOptions{})
		if err != nil || res.Deleted != len(tt.want) {
			t.Errorf("%s: deleted = %+v, %v", tt.def, res, err)
		}
	}
}

// pages reads a search hit by hit, each page after the sort values of the last
// one, and returns the IDs and the sort values.
func pages(t *testing.T, c *Cluster, names, sort string, n int) (ids, sorts []string) {
	t.Helper()

	after := ""

	for range n {
		res, err := c.Search(names, []byte(`{"size":1,"sort":`+sort+after+`}`), ResolveOptions{})
		if err != nil || len(res.Hits.Hits) != 1 {
			t.Fatalf("%s%s: %+v, %v", sort, after, res, err)
		}

		raw, err := json.Marshal(res.Hits.Hits[0].Sort)
		if err != nil {
			t.Fatal(err)
		}

		ids, sorts = append(ids, res.Hits.Hits[0].ID), append(sorts, string(raw))
		after = `,"search_after":` + string(raw)
	}

	return ids, sorts
}

// A document without a number sorts by the smallest or the largest value of the
// type, and that value is where the next page starts.
func TestMissingNumbers(t *testing.T) {
	const minInt, maxInt, minLong, maxLong = "-2147483648", "2147483647", "-9223372036854775808", "9223372036854775807"

	for _, tt := range []struct{ def, value, low, high string }{
		{`"long"`, `1`, minLong, maxLong},
		{`"date"`, `1`, minLong, maxLong},
		{`"integer"`, `1`, minInt, maxInt},
		{`"short"`, `1`, minInt, maxInt},
		{`"byte"`, `1`, minInt, maxInt},
		{`"boolean"`, `true`, minInt, maxInt},
		{`"float"`, `1`, `"-Infinity"`, `"Infinity"`},
		{`"double"`, `1`, `"-Infinity"`, `"Infinity"`},
		{`"scaled_float","scaling_factor":10`, `1`, `"-Infinity"`, `"Infinity"`},
	} {
		c, _ := newTestCluster(t)
		mustIndex(t, c, "i", `{"mappings":{"properties":{"f":{"type":`+tt.def+`}}}}`)
		put(t, c, "i", "none", `{"id":1}`)
		put(t, c, "i", "some", `{"id":2,"f":`+tt.value+`}`)
		put(t, c, "i", "none2", `{"id":3}`)

		for _, order := range []struct{ order, missing, value, want string }{
			{"asc", "_last", tt.high, "some none none2"},
			{"asc", "_first", tt.low, "none none2 some"},
			{"desc", "_last", tt.low, "some none none2"},
			{"desc", "_first", tt.high, "none none2 some"},
		} {
			sort := `[{"f":{"order":"` + order.order + `","missing":"` + order.missing + `"}},"id"]`

			ids, sorts := pages(t, c, "i", sort, 3)
			if got := strings.Join(ids, " "); got != order.want {
				t.Errorf("%s %s = %s, want %s", tt.def, sort, got, order.want)
			}

			for i, id := range ids {
				if id != "some" && !strings.HasPrefix(sorts[i], "["+order.value+",") {
					t.Errorf("%s %s: missing sorts as %s, want %s", tt.def, sort, sorts[i], order.value)
				}
			}
		}
	}
}

// A page that ends with the missing decimal of one index goes on in an index of
// whole numbers.
func TestMissingNumberAcrossMappings(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "a", `{"mappings":{"properties":{"f":{"type":"double"},"id":{"type":"long"}}}}`)
	mustIndex(t, c, "b", `{"mappings":{"properties":{"f":{"type":"long"},"id":{"type":"long"}}}}`)
	put(t, c, "a", "decimal", `{"id":1}`)
	put(t, c, "b", "whole", `{"id":2,"f":1}`)

	for sort, want := range map[string]string{
		`[{"f":{"order":"desc","missing":"_first"}},"id"]`: "decimal whole",
		`[{"f":{"order":"asc","missing":"_first"}},"id"]`:  "decimal whole",
	} {
		if ids, _ := pages(t, c, "a,b", sort, 2); strings.Join(ids, " ") != want {
			t.Errorf("%s = %v, want %s", sort, ids, want)
		}
	}
}

// Pages over indexes that map a number in different ways hold every hit once, in
// the order of a search without pages.
func TestPagesAcrossNumberTypes(t *testing.T) {
	for _, tt := range []struct {
		first, second string
		docs          [][2]string // the index and the document
		want          string
	}{
		{"long", "double", [][2]string{{"a", `{"n":9007199254740993,"id":1}`}, {"a", `{"n":9007199254740992,"id":2}`}, {"b", `{"id":3}`}}, "1 2 3"},
		{"long", "double", [][2]string{{"a", `{"n":1,"id":2}`}, {"b", `{"n":1.5,"id":1}`}, {"a", `{"n":2,"id":3}`}}, "2 1 3"},
		{"long", "float", [][2]string{{"a", `{"n":16777217,"id":1}`}, {"b", `{"n":16777216,"id":2}`}, {"a", `{"n":16777218,"id":3}`}}, "2 1 3"},
		{"float", "double", [][2]string{{"a", `{"n":0.1,"id":1}`}, {"b", `{"n":0.1,"id":2}`}, {"b", `{"n":0.2,"id":3}`}}, "2 1 3"},
		{"long", "double", [][2]string{{"a", `{"id":2}`}, {"b", `{"id":1}`}, {"b", `{"n":1.5,"id":3}`}}, "3 2 1"},
	} {
		c, _ := newTestCluster(t)
		mustIndex(t, c, "a", `{"mappings":{"properties":{"n":{"type":"`+tt.first+`"},"id":{"type":"long"}}}}`)
		mustIndex(t, c, "b", `{"mappings":{"properties":{"n":{"type":"`+tt.second+`"},"id":{"type":"long"}}}}`)

		for _, d := range tt.docs {
			_, id, _ := strings.Cut(strings.TrimSuffix(d[1], "}"), `"id":`)
			put(t, c, d[0], id, d[1])
		}

		ids, sorts := pages(t, c, "a,b", `["n","id"]`, len(tt.docs))
		if got := strings.Join(ids, " "); got != tt.want {
			t.Errorf("%s and %s %v = %s %v, want %s", tt.first, tt.second, tt.docs, got, sorts, tt.want)
		}
	}
}

func TestUnmappedTypes(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{}`)

	sort := func(kind string) error {
		_, err := c.Search("i", []byte(`{"sort":[{"f":{"order":"asc","unmapped_type":"`+kind+`"}}]}`), ResolveOptions{})

		return err
	}

	for _, kind := range []string{"long", "keyword", "string", "date", "boolean"} {
		if err := sort(kind); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}

	wantError(t, sort("banana"), cerrors.InvalidArgument, illegalArgument)
	wantError(t, sort("text"), cerrors.InvalidArgument, illegalArgument)
	wantError(t, sort("ip"), cerrors.Unimplemented, driver.TypeUnsupported)
}

// An index keeps -0.0 and 0.0 of a float or a double apart.
func TestNegativeZero(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"f":{"type":"double"},"s":{"type":"scaled_float","scaling_factor":10}}}}`)
	put(t, c, "i", "plus", `{"f":0.0,"s":-0.0}`)
	put(t, c, "i", "minus", `{"f":-0.0,"s":0.0}`)
	put(t, c, "i", "whole", `{"f":-0}`)

	for query, want := range map[string]string{
		`{"term":{"f":0.0}}`: "plus whole", `{"term":{"f":-0.0}}`: "minus", `{"term":{"f":-0}}`: "plus whole",
		`{"range":{"f":{"gte":0.0}}}`: "plus whole", `{"range":{"f":{"lt":0.0}}}`: "minus",
		`{"term":{"s":-0.0}}`: "plus minus", `{"range":{"s":{"gte":0.0}}}`: "plus minus", `{"range":{"s":{"lte":-0.0}}}`: "plus minus",
	} {
		if got := strings.Join(searchIDs(t, c, `{"sort":["_doc"],"query":`+query+`}`), " "); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}

	for sort, want := range map[string]string{
		`["f","_doc"]`: "minus plus whole", `[{"f":"desc"},"_doc"]`: "plus whole minus",
	} {
		if ids, sorts := pages(t, c, "i", sort, 3); strings.Join(ids, " ") != want {
			t.Errorf("%s = %v %v, want %s", sort, ids, sorts, want)
		}
	}
}
