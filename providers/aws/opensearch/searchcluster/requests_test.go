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
