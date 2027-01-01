package searchcluster

import (
	"reflect"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// The case that matters most for a partial date: a delete by query up to "2024"
// must not reach past January 1.
func TestDeleteByPartialDate(t *testing.T) {
	for _, tt := range []struct{ bound, left string }{
		{"2024", "1 2 3 4 day2"},
		// The date before "||" is not rounded up, only a "/" step is.
		{"2024-01-01||", "1 2 3 4 day1 day2"}, {"2024-01-01||+1d", "1 2 3 4 day2"}, {"2024-01-01||+1d/d", "1 2 3 4"},
	} {
		c := seedBooks(t)
		put(t, c, "i", "day1", `{"when":"2024-01-01T12:00:00Z"}`)
		put(t, c, "i", "day2", `{"when":"2024-01-02T12:00:00Z"}`)

		if _, err := c.DeleteByQuery("i", []byte(`{"query":{"range":{"when":{"lte":"`+tt.bound+`"}}}}`), nil, ResolveOptions{}); err != nil {
			t.Fatal(err)
		}

		if got := strings.Join(searchIDs(t, c, `{"sort":["_doc"]}`), " "); got != tt.left {
			t.Errorf("after a delete up to %s = %s, want %s", tt.bound, got, tt.left)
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

	res, err := c.DeleteByQuery("i", []byte(`{"query":{"bool":{"must_not":{"exists":{"field":"f"}}}}}`), nil, ResolveOptions{})
	if err != nil || res.Deleted != 3 {
		t.Fatalf("deleted = %+v, %v, want 3", res, err)
	}
}

// A search_after value gets the numeric type of the field.
func TestSearchAfterHasTheTypeOfTheField(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"l":{"type":"long"},"i":{"type":"integer"},"f":{"type":"float"},
		"s":{"type":"scaled_float","scaling_factor":10},"d":{"type":"date","format":"yyyy-MM-dd"},"b":{"type":"boolean"}}}}`)
	put(t, c, "i", "1", `{"l":9007199254740992,"i":2,"f":0.1,"s":0.1,"d":"1970-01-02","b":false}`)
	put(t, c, "i", "2", `{"l":9007199254740993,"i":3,"f":0.2,"s":0.2,"d":"1970-01-03","b":true}`)

	for _, tt := range []struct{ field, after, want string }{
		{"l", `"9007199254740992"`, "2"}, {"l", `9007199254740992`, "2"}, {"l", `"9007199254740992.0"`, "2"}, {"l", `-0.5`, "1 2"},
		{"i", `2.9`, "2"}, {"i", `"2"`, "2"}, {"f", `0.1`, "2"}, {"f", `"0.1"`, "2"}, {"s", `0.1`, "2"},
		{"d", `86400000`, "2"}, {"d", `"1970-01-02"`, "2"}, {"b", `0`, "2"}, {"_doc", `-1`, "1 2"},
		// A number out of the range of the type is beyond every value.
		{"f", `1e39`, ""}, {"f", `-1e39`, "1 2"}, {"i", `3000000000`, ""}, {"l", `1e300`, ""}, {"l", `-1e300`, "1 2"},
	} {
		if got := strings.Join(searchIDs(t, c, `{"sort":["`+tt.field+`"],"search_after":[`+tt.after+`]}`), " "); got != tt.want {
			t.Errorf("%s after %s = %q, want %q", tt.field, tt.after, got, tt.want)
		}
	}

	for _, tt := range []struct {
		field, after string
		code         cerrors.Code
		typ          string
	}{
		{"d", `"now"`, cerrors.Internal, "illegal_state_exception"}, {"d", `"now-1d"`, cerrors.Internal, "illegal_state_exception"},
		{"d", `"86400000"`, cerrors.InvalidArgument, illegalArgument}, {"i", `"2.5"`, cerrors.InvalidArgument, illegalArgument},
		{"i", `"2147483648"`, cerrors.InvalidArgument, illegalArgument},
		{"l", `"x"`, cerrors.InvalidArgument, illegalArgument}, {"f", `"x"`, cerrors.InvalidArgument, illegalArgument},
	} {
		_, err := c.Search("i", []byte(`{"sort":["`+tt.field+`"],"search_after":[`+tt.after+`]}`), ResolveOptions{})
		wantError(t, err, tt.code, tt.typ)
	}

	wantIDs(t, c, `{"range":{"l":{"lt":9007199254740993}}}`, "1")
}

// Indexes can map one field in different ways.
func TestSortAcrossMappings(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "a", "big", `{"n":9007199254740993}`)
	put(t, c, "b", "decimal", `{"n":9007199254740992.0}`)
	put(t, c, "c", "long", `{"n":9007199254740992}`)
	put(t, c, "a", "small", `{"n":1}`)
	put(t, c, "b", "half", `{"n":1.5}`)

	res, err := c.Search("a,b,c", []byte(`{"sort":["n"]}`), ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	var ids []string
	for i := range res.Hits.Hits {
		ids = append(ids, res.Hits.Hits[i].ID)
	}

	// As doubles the three large numbers are equal, and the index decides.
	if got := strings.Join(ids, " "); got != "small half big decimal long" {
		t.Errorf("sorted = %s", got)
	}

	mustIndex(t, c, "k", `{"mappings":{"properties":{"n":{"type":"keyword"}}}}`)
	put(t, c, "k", "none", `{}`)

	if _, err := c.Search("a,k", []byte(`{"sort":["n"]}`), ResolveOptions{}); err != nil {
		t.Errorf("a missing value has no type: %v", err)
	}

	put(t, c, "k", "text", `{"n":""}`)

	_, err = c.Search("a,k", []byte(`{"sort":["n"]}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
}

func TestEmptySortKeepsScores(t *testing.T) {
	c := seedBooks(t)

	want, err := c.Search("i", []byte(`{}`), ResolveOptions{})
	if err != nil || want.Hits.MaxScore == nil {
		t.Fatalf("search = %+v, %v", want, err)
	}

	if got, err := c.Search("i", []byte(`{"sort":[]}`), ResolveOptions{}); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("with an empty sort = %+v, %v, want %+v", got, err, want)
	}
}

func TestQueriesTakeOneValue(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{"t":"foo","k":"1"}`)

	for _, q := range []string{
		`{"match":{"t":{"query":["foo","bar"]}}}`, `{"match":{"t":{"query":{"text":"foo"}}}}`, `{"match":{"_id":{"query":["1"]}}}`,
		`{"match":{"nosuch":{"query":["foo"]}}}`, `{"match_phrase":{"t":{"query":["foo"]}}}`, `{"term":{"_id":{"value":["1"]}}}`,
		`{"prefix":{"t":{"value":["f"]}}}`, `{"range":{"t":{"gte":["a"]}}}`, `{"multi_match":{"query":["foo"],"fields":["t"]}}`,
		`{"multi_match":{"query":{"a":"foo"},"fields":["_id"]}}`,
	} {
		_, err := c.DeleteByQuery("i", []byte(`{"query":`+q+`}`), nil, ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, "parsing_exception")
	}

	wantIDs(t, c, `{"multi_match":{"query":"foo","fields":["t","k"]}}`, "1")
}

func TestTimeValueLimits(t *testing.T) {
	c := seedBooks(t)

	for _, bad := range []string{"-2s", "9223372036854775808ms", "1.5s", "xs", "--1"} {
		_, err := c.Search("i", []byte(`{"timeout":"`+bad+`"}`), ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, illegalArgument)
	}

	for _, ok := range []string{"-1", "-1s", "0", "2s", "+2 s", "9223372036854775807ms", "3nanos", "3micros", "3h", "3d"} {
		if _, err := c.Search("i", []byte(`{"timeout":"`+ok+`"}`), ResolveOptions{}); err != nil {
			t.Errorf("timeout %s: %v", ok, err)
		}
	}
}

func TestBulkChecksEveryIDFirst(t *testing.T) {
	c, _ := newTestCluster(t)
	long := strings.Repeat("x", 513)

	for _, action := range []string{
		`{"index":{"_id":"` + long + `"}}` + "\n{}", `{"create":{"_id":"` + long + `"}}` + "\n{}", `{"update":{"_id":"` + long + `"}}` + "\n{\"doc\":{}}",
	} {
		_, err := c.Bulk("i", []byte(`{"index":{"_id":"1"}}`+"\n{}\n"+action+"\n"))
		wantError(t, err, cerrors.InvalidArgument, "action_request_validation_exception")
	}

	if n := c.Stats().Documents; n != 0 {
		t.Fatalf("%d documents after the refused requests", n)
	}

	res, err := c.Bulk("i", []byte(`{"index":{"_id":"1"}}`+"\n{}\n"+`{"delete":{"_id":"`+long+`"}}`+"\n"))
	if err != nil || len(res) != 2 || res[1].Err != nil {
		t.Fatalf("bulk with a delete of a long ID = %+v, %v", res, err)
	}
}

func TestClauseCountOfImpossibleBools(t *testing.T) {
	c := seedBooks(t)

	// outer has 600 queries of two terms and one match_none.
	outer := func(extra string) string {
		return should(list(600, func(i int) string {
			return `{"bool":{` + extra + `"should":[` + tagTerm(2*i) + `,` + tagTerm(2*i+1) + `,{"match_none":{}}],"minimum_should_match":3}}`
		}))
	}

	wantIDs(t, c, outer(""), "")
	wantIDs(t, c, outer(`"must":{"term":{"n":1}},`), "")

	_, err := c.Search("i", []byte(`{"query":`+strings.ReplaceAll(outer(""), `_match":3`, `_match":2`)+`}`), ResolveOptions{})
	wantError(t, err, cerrors.Internal, "too_many_nested_clauses")
}

func TestDeleteByQueryBatches(t *testing.T) {
	match := []byte(`{"query":{"match_all":{}}}`)
	size := func(n int) *int { return &n }

	for _, tt := range []struct {
		size *int
		want int
	}{{nil, 1}, {size(1), 4}, {size(3), 2}, {size(4), 1}} {
		if res, err := seedBooks(t).DeleteByQuery("i", match, tt.size, ResolveOptions{}); err != nil || res.Batches != tt.want || res.Deleted != 4 {
			t.Errorf("batches = %+v, %v, want %d", res, err, tt.want)
		}
	}

	c := seedBooks(t)
	_, err := c.DeleteByQuery("i", match, size(0), ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, "action_request_validation_exception")

	for _, n := range []int{-1, 10001} {
		_, err = c.DeleteByQuery("i", match, size(n), ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, illegalArgument)
	}
}
