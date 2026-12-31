package searchcluster

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// The case that matters most for a partial date: a delete by query up to "2024"
// must not reach past January 1.
func TestDeleteByPartialDate(t *testing.T) {
	c := seedBooks(t)
	put(t, c, "i", "new year", `{"when":"2024-01-01T12:00:00Z"}`)

	res, err := c.DeleteByQuery("i", []byte(`{"query":{"range":{"when":{"lte":"2024"}}}}`), ResolveOptions{})
	if err != nil || res.Deleted != 1 {
		t.Fatalf("deleted = %+v, %v, want one document", res, err)
	}

	wantIDs(t, c, `{"match_all":{}}`, "1 2 3 4")

	// The date before "||" is not rounded up, only a "/" step is.
	put(t, c, "i", "next day", `{"when":"2024-01-02T12:00:00Z"}`)

	for bound, want := range map[string]int{"2024-01-01||+1d": 0, "2024-01-01||+1d/d": 1} {
		body := `{"query":{"range":{"when":{"gt":"2024-01-01","lte":"` + bound + `"}}}}`
		if res, err := c.DeleteByQuery("i", []byte(body), ResolveOptions{}); err != nil || res.Deleted != want {
			t.Errorf("up to %s deleted = %+v, %v, want %d", bound, res, err, want)
		}
	}
}

func TestConditionalUpdates(t *testing.T) {
	c, _ := newTestCluster(t)
	one := int64(1)

	const (
		invalid = "action_request_validation_exception"
		upsert  = `{"doc":{"a":1},"upsert":{"a":1}}`
	)

	for body, o := range map[string]WriteOptions{
		upsert:                                 {IfPrimaryTerm: &one},
		`{"doc":{"a":1}}`:                      {IfSeqNo: &one},
		upsert + " ":                           {IfSeqNo: &one, IfPrimaryTerm: &one},
		`{"doc":{"a":1},"doc_as_upsert":true}`: {IfSeqNo: &one, IfPrimaryTerm: &one},
	} {
		_, err := c.UpdateDocument("i", "1", []byte(body), o)
		wantError(t, err, cerrors.InvalidArgument, invalid)
	}

	_, err := c.IndexDocument("i", "1", []byte(`{}`), WriteOptions{IfPrimaryTerm: &one})
	wantError(t, err, cerrors.InvalidArgument, invalid)

	if c.IndexExists("i") {
		t.Error("a refused write created the index")
	}
}

func TestInvalidValuesInRequests(t *testing.T) {
	c := seedBooks(t)

	for _, body := range []string{`{"doc":{},"doc_as_upsert":"yes"}`, `{"doc":{},"detect_noop":0}`} {
		_, err := c.UpdateDocument("i", "1", []byte(body), WriteOptions{})
		wantError(t, err, cerrors.InvalidArgument, "parsing_exception")
	}

	for body, typ := range map[string]string{
		`{"version":"yes"}`: "parsing_exception", `{"timeout":"soon"}`: illegalArgument, `{"timeout":10}`: illegalArgument,
		`{"timeout":"1M"}`: illegalArgument,
	} {
		_, err := c.Search("i", []byte(body), ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, typ)
	}

	for _, ok := range []string{`"10s"`, `"1m"`, `"5MS"`, "-1", "0"} {
		if _, err := c.Search("i", []byte(`{"timeout":`+ok+`}`), ResolveOptions{}); err != nil {
			t.Errorf("timeout %s: %v", ok, err)
		}
	}

	for _, id := range []string{`{"a":1}`, `["1"]`} {
		for _, body := range []string{`{"ids":[` + id + `]}`, `{"docs":[{"_id":` + id + `}]}`} {
			_, err := c.MultiGet(&driver.MultiGetInput{Index: "i", Body: []byte(body)})
			wantError(t, err, cerrors.InvalidArgument, "parsing_exception")
		}
	}
}

func TestForbidNoIndices(t *testing.T) {
	c := seedBooks(t)

	for _, names := range []string{"zz*", "zz*,i", "i,zz*"} {
		_, err := c.Count(names, nil, ResolveOptions{ForbidNoIndices: true})
		wantError(t, err, cerrors.NotFound, "index_not_found_exception")

		if _, err := c.Count(names, nil, ResolveOptions{}); err != nil {
			t.Errorf("%s with allow_no_indices: %v", names, err)
		}
	}
}

func TestClauseCountOfDroppedAndRepeatedClauses(t *testing.T) {
	c := seedBooks(t)
	wide := list(11, func(i int) string {
		return should(list(100, func(j int) string { return tagTerm(i*100 + j) }))
	})

	// A bool that can match nothing is dropped before its lists are merged.
	wantIDs(t, c, `{"bool":{"must":{"match_none":{}},"should":`+wide+`}}`, "")

	// Repeated clauses each count towards a minimum above one.
	pair := `{"bool":{"must":[` + tagTerm(1) + `,` + tagTerm(2) + `]}}`
	repeated := `{"bool":{"should":` + list(600, func(int) string { return pair }) + `,"minimum_should_match":`

	wantIDs(t, c, repeated+"1}}", "")

	_, err := c.Search("i", []byte(`{"query":`+repeated+`2}}}`), ResolveOptions{})
	wantError(t, err, cerrors.Internal, "too_many_nested_clauses")

	wantIDs(t, c, `{"bool":{"should":[{"term":{"tag":"a"}},{"term":{"tag":"a"}}],"minimum_should_match":2}}`, "1")
}

// A sort value of a date is in milliseconds, also one that looks like a year.
func TestSearchAfterEarlyDate(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"d":{"type":"date"}}}}`)
	put(t, c, "i", "1", `{"d":"1970-01-01T00:00:02.024Z"}`)
	put(t, c, "i", "2", `{"d":"1980-01-01"}`)

	if got := strings.Join(searchIDs(t, c, `{"sort":["d"],"search_after":[2024]}`), " "); got != "2" {
		t.Fatalf("after 2024 ms = %q, want 2", got)
	}
}

// Every index reads the cursor with its own mapping or the unmapped_type, also
// when it is the first one or has no hit.
func TestSearchAfterAcrossIndexes(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "a", "none", `{}`)
	put(t, c, "b", "x", `{"tag":"x","at":"2024-01-01"}`)
	put(t, c, "b", "z", `{"tag":"z","at":"2024-01-03"}`)

	for _, tt := range []struct{ field, kind, missing, after, want string }{
		{"tag.keyword", "keyword", "_first", `"x"`, "z"},
		{"tag.keyword", "keyword", "_last", `"x"`, "z none"},
		{"tag.keyword", "keyword", "_first", `null`, "x z"},
		{"at", "date", "_last", `"2024-01-02"`, "z none"},
	} {
		body := `{"sort":[{"` + tt.field + `":{"order":"asc","unmapped_type":"` + tt.kind + `","missing":"` + tt.missing +
			`"}}],"search_after":[` + tt.after + `]}`

		res, err := c.Search("a,b", []byte(body), ResolveOptions{})
		if err != nil {
			t.Errorf("%s: %v", body, err)

			continue
		}

		var ids []string
		for i := range res.Hits.Hits {
			ids = append(ids, res.Hits.Hits[i].ID)
		}

		if got := strings.Join(ids, " "); got != tt.want || res.Hits.Total.Value != 3 {
			t.Errorf("%s = %q of %d, want %q of 3", body, got, res.Hits.Total.Value, tt.want)
		}
	}

	_, err := c.Search("b", []byte(`{"query":{"match_none":{}},"sort":["at"],"search_after":["no date"]}`), ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, illegalArgument)
}

// The members of a sort object are sort keys in the order they are written.
func TestSortObjectKeepsItsOrder(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{"n":1,"m":1,"tag":"a"}`)
	put(t, c, "i", "2", `{"n":2,"m":1,"tag":"z"}`)

	for sort, want := range map[string]string{
		`{"n":"asc","tag.keyword":"desc"}`:                       "1 2",
		`{"tag.keyword":"desc","n":"asc"}`:                       "2 1",
		`[{"m":"asc","tag.keyword":{"order":"desc"},"n":"asc"}]`: "2 1",
		`[ "m", {"n":"asc","tag.keyword":"desc"}]`:               "1 2",
		`"n"`: "1 2",
	} {
		for range 40 {
			if got := strings.Join(searchIDs(t, c, `{"sort": `+sort+`}`), " "); got != want {
				t.Fatalf("%s = %s, want %s", sort, got, want)
			}
		}
	}

	for _, bad := range []string{`null`, `1`, `[1]`, `[null]`, `{"n":"up"}`} {
		_, err := c.Search("i", []byte(`{"sort":`+bad+`}`), ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, illegalArgument)
	}
}

// A text value without terms exists, but does not count in scores or sort.
func TestTextWithoutTermsExists(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"f":{"type":"text","fielddata":true},"off":{"type":"text","index":false}}}}`)
	put(t, c, "i", "word", `{"f":"word","off":"x"}`)

	score := func() string {
		res, err := c.Search("i", []byte(`{"query":{"match":{"f":"word"}}}`), ResolveOptions{})
		if err != nil || len(res.Hits.Hits) != 1 {
			t.Fatalf("match = %+v, %v", res, err)
		}

		return res.Hits.Hits[0].Score.String()
	}

	alone := score()

	put(t, c, "i", "empty", `{"f":""}`)
	put(t, c, "i", "marks", `{"f":["!?"]}`)
	put(t, c, "i", "null", `{"f":null}`)
	put(t, c, "i", "list", `{"f":[]}`)
	put(t, c, "i", "none", `{}`)

	if got := score(); got != alone {
		t.Errorf("score = %v, want %v as without the empty values", got, alone)
	}

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	back, _ := newTestCluster(t)
	if err := back.Restore(raw); err != nil {
		t.Fatal(err)
	}

	for _, x := range []*Cluster{c, back} {
		wantIDs(t, x, `{"exists":{"field":"f"}}`, "word empty marks")
		wantIDs(t, x, `{"exists":{"field":"off"}}`, "")
	}

	if got := strings.Join(searchIDs(t, c, `{"sort":["f","_doc"]}`), " "); got != "word empty marks null list none" {
		t.Errorf("sorted = %s", got)
	}

	res, err := c.DeleteByQuery("i", []byte(`{"query":{"bool":{"must_not":{"exists":{"field":"f"}}}}}`), ResolveOptions{})
	if err != nil || res.Deleted != 3 {
		t.Fatalf("deleted = %+v, %v, want 3", res, err)
	}
}
