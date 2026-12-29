package searchengine

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

var testNow = time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)

func newTestCluster(t *testing.T) (*Cluster, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(testNow)
	c := New(clock)
	c = c.WithProfile(&Profile{ClusterName: "123456789012:d", EngineVersion: "OpenSearch_2.11", DataNodes: 2})

	return c, clock
}

func mustIndex(t *testing.T, c *Cluster, name, body string) {
	t.Helper()

	if err := c.CreateIndex(name, []byte(body)); err != nil {
		t.Fatalf("CreateIndex(%s): %v", name, err)
	}
}

func put(t *testing.T, c *Cluster, name, id, doc string) *WriteResult {
	t.Helper()

	res, err := c.IndexDocument(name, id, []byte(doc), WriteOptions{})
	if err != nil {
		t.Fatalf("IndexDocument(%s/%s): %v", name, id, err)
	}

	return res
}

func wantError(t *testing.T, err error, status int, typ string) {
	t.Helper()

	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want %d %s", err, status, typ)
	}

	root, _ := e.Object()["root_cause"].([]any)
	if e.Status != status || (e.Type != typ && !strings.Contains(fmt.Sprint(root), typ)) {
		t.Fatalf("error = %d %s (%s), want %d %s", e.Status, e.Type, e.Reason, status, typ)
	}
}

func searchIDs(t *testing.T, c *Cluster, body string) []string {
	t.Helper()

	res, err := c.Search("i", []byte(body), ResolveOptions{})
	if err != nil {
		t.Fatalf("Search(%s): %v", body, err)
	}

	ids := []string{}
	for _, h := range res.Hits.Hits {
		ids = append(ids, h.ID)
	}

	return ids
}

func seedBooks(t *testing.T) *Cluster {
	t.Helper()

	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"mappings":{"properties":{"tag":{"type":"keyword"},"n":{"type":"integer"},"when":{"type":"date"},
		"price":{"type":"double"},"ok":{"type":"boolean"},"title":{"type":"text","fields":{"raw":{"type":"keyword"}}}}}}`)
	put(t, c, "i", "1", `{"title":"The quick brown fox","tag":"a","n":1,"when":"2024-01-10","price":1.5,"ok":true}`)
	put(t, c, "i", "2", `{"title":"quick foxes and brown bears","tag":["b","ab"],"n":5,"when":"2024-06-01T10:00:00Z","price":10,"ok":false}`)
	put(t, c, "i", "3", `{"title":"lazy dog","tag":"c","n":9,"when":"2025-02-01","price":99.99}`)
	put(t, c, "i", "4", `{"other":{"deep":"x"}}`)

	return c
}

func TestQueries(t *testing.T) {
	c := seedBooks(t)

	tests := []struct{ query, want string }{
		{`{"match_all":{}}`, "1 2 3 4"},
		{`{"match_none":{}}`, ""},
		{`{"match":{"title":"QUICK dog"}}`, "1 2 3"},
		{`{"match":{"title":{"query":"quick fox","operator":"and"}}}`, "1"},
		{`{"match":{"title":{"query":"quick brown dog","minimum_should_match":2}}}`, "1 2"},
		{`{"match":{"title":{"query":"quick brown dog","minimum_should_match":"-34%"}}}`, "1 2"},
		{`{"match_phrase":{"title":"quick brown"}}`, "1"},
		{`{"match_phrase":{"title":"brown quick"}}`, ""},
		{`{"multi_match":{"query":"dog","fields":["title^2","tag"]}}`, "3"},
		{`{"term":{"tag":"ab"}}`, "2"},
		{`{"term":{"title":"Quick"}}`, ""},
		{`{"term":{"title.raw":"lazy dog"}}`, "3"},
		{`{"term":{"n":5}}`, "2"},
		{`{"term":{"n":"5"}}`, "2"},
		{`{"term":{"n":5.5}}`, ""},
		{`{"term":{"ok":true}}`, "1"},
		{`{"term":{"when":"2024-01-10"}}`, "1"},
		{`{"term":{"nosuch":"x"}}`, ""},
		{`{"terms":{"tag":["a","c"]}}`, "1 3"},
		{`{"terms":{"n":[1,9,100]}}`, "1 3"},
		{`{"range":{"n":{"gt":1,"lte":9}}}`, "2 3"},
		{`{"range":{"n":{"gte":1.5}}}`, "2 3"},
		{`{"range":{"price":{"lt":10}}}`, "1"},
		{`{"range":{"when":{"gte":"2024-01-01","lt":"2025-01-01"}}}`, "1 2"},
		{`{"range":{"when":{"lte":"2024-06-01"}}}`, "1 2"},
		{`{"range":{"when":{"gt":"2024-06-01"}}}`, "3"},
		{`{"range":{"when":{"gte":"now-2y/d"}}}`, "2 3"},
		{`{"range":{"tag":{"gte":"b"}}}`, "2 3"},
		{`{"exists":{"field":"ok"}}`, "1 2"},
		{`{"exists":{"field":"other"}}`, "4"},
		{`{"prefix":{"tag":"a"}}`, "1 2"},
		{`{"wildcard":{"title.raw":"*fox*"}}`, "1 2"},
		{`{"wildcard":{"tag":{"value":"?"}}}`, "1 2 3"},
		{`{"ids":{"values":["4","1","zz"]}}`, "1 4"},
		{`{"bool":{"must":{"match":{"title":"quick"}},"must_not":[{"term":{"tag":"a"}}]}}`, "2"},
		{`{"bool":{"filter":[{"range":{"n":{"gte":1}}}],"should":[{"term":{"tag":"a"}}]}}`, "1 2 3"},
		{`{"bool":{"should":[{"term":{"tag":"a"}},{"term":{"tag":"c"}}]}}`, "1 3"},
		{`{"bool":{"should":[{"term":{"tag":"a"}}],"minimum_should_match":0}}`, "1"},
		{`{"bool":{}}`, "1 2 3 4"},
		{`{"constant_score":{"filter":{"term":{"tag":"a"}},"boost":3}}`, "1"},
	}
	for _, tc := range tests {
		got := strings.Join(searchIDs(t, c, `{"sort":["_doc"],"query":`+tc.query+`}`), " ")
		if got != tc.want {
			t.Errorf("%s = %q, want %q", tc.query, got, tc.want)
		}

		n, _, err := c.Count("i", []byte(`{"query":`+tc.query+`}`), ResolveOptions{})
		if err != nil || n != len(strings.Fields(tc.want)) {
			t.Errorf("count %s = %d, %v", tc.query, n, err)
		}
	}
}

func TestQueryErrors(t *testing.T) {
	c := seedBooks(t)

	tests := []struct {
		body   string
		status int
		typ    string
	}{
		{`{"query":{"foo":{}}}`, 400, "parsing_exception"},
		{`{"query":{"match":{"title":"a","tag":"b"}}}`, 400, "parsing_exception"},
		{`{"query":{"fuzzy":{"title":"a"}}}`, 501, "unsupported_operation_exception"},
		{`{"query":{"query_string":{"query":"a"}}}`, 501, "unsupported_operation_exception"},
		{`{"query":{"match":{"title":{"query":"a","fuzziness":"AUTO"}}}}`, 501, "unsupported_operation_exception"},
		{`{"query":{"bool":{"must":[{"nested":{"path":"x","query":{}}}]}}}`, 501, "unsupported_operation_exception"},
		{`{"query":{"term":{"n":"abc"}}}`, 400, "query_shard_exception"},
		{`{"query":{"range":{"when":{"gte":"garbage"}}}}`, 400, "parse_exception"},
		{`{"aggs":{"a":{"terms":{"field":"tag"}}}}`, 501, "unsupported_operation_exception"},
		{`{"highlight":{}}`, 501, "unsupported_operation_exception"},
		{`{"nonsense":1}`, 400, "parsing_exception"},
		{`{"size":10001}`, 400, "illegal_argument_exception"},
		{`{"size":-1}`, 400, "illegal_argument_exception"},
		{`{"sort":["title"]}`, 400, "illegal_argument_exception"},
		{`{"sort":["nosuch"]}`, 400, "query_shard_exception"},
		{`{"sort":["n"],"search_after":[1,2]}`, 400, "illegal_argument_exception"},
		{`{"query":`, 400, "parsing_exception"},
	}
	for _, tc := range tests {
		t.Run(tc.body, func(t *testing.T) {
			_, err := c.Search("i", []byte(tc.body), ResolveOptions{})
			wantError(t, err, tc.status, tc.typ)
		})
	}

	deep := strings.Repeat(`{"bool":{"must":`, 25) + `{"match_all":{}}` + strings.Repeat(`}}`, 25)
	_, err := c.Search("i", []byte(`{"query":`+deep+`}`), ResolveOptions{})
	wantError(t, err, 400, "illegal_argument_exception")
}

// The expected scores are the well-known ones a one-shard index reports.
func TestScores(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{"t":"hello world"}`)

	score := func(body string) string {
		t.Helper()

		res, err := c.Search("i", []byte(body), ResolveOptions{})
		if err != nil || res.Hits.MaxScore == nil {
			t.Fatalf("Search: %v %+v", err, res)
		}

		return res.Hits.MaxScore.String()
	}

	if got := score(`{"query":{"match":{"t":"hello"}}}`); got != "0.2876821" {
		t.Errorf("one document: score = %s, want 0.2876821", got)
	}

	put(t, c, "i", "2", `{"t":"hello there"}`)

	if got := score(`{"query":{"match":{"t":"hello"}}}`); got != "0.18232156" {
		t.Errorf("two documents: score = %s, want 0.18232156", got)
	}

	if got := score(`{"query":{"match":{"t":"world"}}}`); got != "0.6931472" {
		t.Errorf("rare term: score = %s, want 0.6931472", got)
	}

	// OpenSearch 3 dropped the (k1 + 1) factor of 2.2.
	c = c.WithProfile(&Profile{EngineVersion: "OpenSearch_3.1", DataNodes: 1})

	if got := score(`{"query":{"match":{"t":"hello"}}}`); got != "0.082873434" {
		t.Errorf("OpenSearch 3: score = %s, want 0.082873434", got)
	}

	if ids := searchIDs(t, c, `{"query":{"match":{"t":"hello there"}}}`); ids[0] != "2" {
		t.Errorf("best match first: %v", ids)
	}
}

func TestSortAndPaging(t *testing.T) {
	c := seedBooks(t)

	tests := []struct{ body, want string }{
		{`{"sort":[{"n":"desc"}]}`, "3 2 1 4"},
		{`{"sort":[{"n":{"order":"asc","missing":"_first"}}]}`, "4 1 2 3"},
		{`{"sort":[{"tag":{"order":"desc"}}]}`, "3 2 1 4"},
		{`{"sort":[{"tag":"asc"}]}`, "1 2 3 4"},
		{`{"sort":["ok",{"n":"asc"}]}`, "2 1 3 4"},
		{`{"sort":["n"],"from":1,"size":2}`, "2 3"},
		{`{"sort":["n"],"search_after":[1]}`, "2 3 4"},
		{`{"sort":[{"when":"desc"}],"search_after":[1738368000000]}`, "2 1 4"},
		{`{"size":0}`, ""},
		{`{"from":50}`, ""},
	}
	for _, tc := range tests {
		if got := strings.Join(searchIDs(t, c, tc.body), " "); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.body, got, tc.want)
		}
	}

	res, err := c.Search("i", []byte(`{"sort":["n"],"size":1,"version":true,"seq_no_primary_term":true,"track_total_hits":2,`+
		`"_source":{"includes":["t*","n"],"excludes":["tag"]}}`), ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	got, _ := json.Marshal(res.Hits)
	want := `{"total":{"value":2,"relation":"gte"},"max_score":null,"hits":[{"_index":"i","_id":"1","_version":1,"_seq_no":0,` +
		`"_primary_term":1,"_score":null,"_source":{"n":1,"title":"The quick brown fox"},"sort":[1]}]}`

	if string(got) != want {
		t.Errorf("hits = %s\nwant   %s", got, want)
	}
}

func TestDocumentLifecycle(t *testing.T) {
	c, clock := newTestCluster(t)

	if r := put(t, c, "i", "1", `{"a": 1,  "b": {"c": "x"}}`); r.Status() != 201 || r.Version != 1 || r.SeqNo != 0 || r.Shards.Total != 2 {
		t.Fatalf("create = %+v", r)
	}

	_, err := c.IndexDocument("i", "1", []byte(`{}`), WriteOptions{Create: true})
	wantError(t, err, 409, "version_conflict_engine_exception")

	seq, term, stale := int64(0), int64(1), int64(7)
	_, err = c.IndexDocument("i", "1", []byte(`{}`), WriteOptions{IfSeqNo: &stale, IfPrimaryTerm: &term})
	wantError(t, err, 409, "version_conflict_engine_exception")
	_, err = c.IndexDocument("i", "1", []byte(`{}`), WriteOptions{IfSeqNo: &seq})
	wantError(t, err, 400, "action_request_validation_exception")

	r, err := c.UpdateDocument("i", "1", []byte(`{"doc":{"b":{"d":2}}}`), WriteOptions{IfSeqNo: &seq, IfPrimaryTerm: &term})
	if err != nil || r.Result != "updated" || r.Version != 2 {
		t.Fatalf("update = %+v, %v", r, err)
	}

	r, err = c.UpdateDocument("i", "1", []byte(`{"doc":{"a":1}}`), WriteOptions{})
	if err != nil || r.Result != "noop" || r.Version != 2 {
		t.Fatalf("noop = %+v, %v", r, err)
	}

	g, err := c.GetDocument("i", "1")
	if err != nil || !g.Found || string(g.Source) != `{"a":1,"b":{"c":"x","d":2}}` {
		t.Fatalf("get = %+v %s, %v", g, g.Source, err)
	}

	r, _ = c.DeleteDocument("i", "1", WriteOptions{})
	if r.Result != "deleted" || r.Version != 3 {
		t.Fatalf("delete = %+v", r)
	}

	if r, _ = c.DeleteDocument("i", "zz", WriteOptions{}); r.Status() != 404 || r.Result != "not_found" {
		t.Fatalf("delete missing = %+v", r)
	}

	// A quick re-create continues the version; after a minute it starts over.
	if r = put(t, c, "i", "1", `{}`); r.Version != 4 {
		t.Fatalf("re-create version = %d, want 4", r.Version)
	}

	_, _ = c.DeleteDocument("i", "1", WriteOptions{})
	clock.Advance(2 * time.Minute)

	if r = put(t, c, "i", "1", `{}`); r.Version != 1 {
		t.Fatalf("late re-create version = %d, want 1", r.Version)
	}

	_, err = c.UpdateDocument("i", "none", []byte(`{"doc":{}}`), WriteOptions{})
	wantError(t, err, 404, "document_missing_exception")
	_, err = c.UpdateDocument("i", "none", []byte(`{"script":"x"}`), WriteOptions{})
	wantError(t, err, 501, "unsupported_operation_exception")
	_, err = c.GetDocument("nope", "1")
	wantError(t, err, 404, "index_not_found_exception")
	_, err = c.IndexDocument("i", "x", []byte(`[1]`), WriteOptions{})
	wantError(t, err, 400, "mapper_parsing_exception")
	_, err = c.IndexDocument("i", strings.Repeat("x", 513), []byte(`{}`), WriteOptions{})
	wantError(t, err, 400, "action_request_validation_exception")

	r, err = c.UpdateDocument("i", "up", []byte(`{"doc":{"k":1},"doc_as_upsert":true}`), WriteOptions{})
	if err != nil || r.Result != "created" {
		t.Fatalf("upsert = %+v, %v", r, err)
	}

	if auto := put(t, c, "i", "", `{}`); len(auto.ID) != 20 {
		t.Fatalf("generated id = %q", auto.ID)
	}
}

func TestDynamicMapping(t *testing.T) {
	c, _ := newTestCluster(t)
	put(t, c, "i", "1", `{"s":"x","l":1,"f":1.5,"b":true,"d":"2024-01-01","d2":"2024/01/01","o":{"k":"v"},"none":null,"e":[],"text":"12-34"}`)

	desc, err := c.GetIndex("i", IndexParts{Mappings: true}, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	str := `{"fields":{"keyword":{"ignore_above":256,"type":"keyword"}},"type":"text"}`
	got, _ := json.Marshal(desc)
	want := `{"i":{"mappings":{"properties":{"b":{"type":"boolean"},"d":{"type":"date"},` +
		`"d2":{"format":"yyyy/MM/dd HH:mm:ss||yyyy/MM/dd||epoch_millis","type":"date"},"f":{"type":"float"},"l":{"type":"long"},` +
		`"o":{"properties":{"k":` + str + `}},"s":` + str + `,"text":` + str + `}}}}`

	if string(got) != want {
		t.Fatalf("mapping = %s\nwant      %s", got, want)
	}

	_, err = c.IndexDocument("i", "2", []byte(`{"l":"abc"}`), WriteOptions{})
	wantError(t, err, 400, "mapper_parsing_exception")

	if g, _ := c.GetDocument("i", "2"); g.Found {
		t.Fatal("a rejected document was stored")
	}
}

func TestStrictAndDisabledDynamic(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "s", `{"mappings":{"dynamic":"strict","properties":{"a":{"type":"long"}}}}`)
	_, err := c.IndexDocument("s", "1", []byte(`{"b":1}`), WriteOptions{})
	wantError(t, err, 400, "strict_dynamic_mapping_exception")

	mustIndex(t, c, "i", `{"mappings":{"dynamic":false,"properties":{"a":{"type":"long"}}}}`)
	put(t, c, "i", "1", `{"a":1,"b":"x"}`)

	if ids := searchIDs(t, c, `{"query":{"match":{"b":"x"}}}`); len(ids) != 0 {
		t.Fatalf("an unmapped field matched: %v", ids)
	}
}

func TestIndexAdmin(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"number_of_shards":2,"index":{"number_of_replicas":"2"}},"mappings":{"properties":{"a":{"type":"text"}}}}`)
	wantError(t, c.CreateIndex("i", nil), 400, "resource_already_exists_exception")
	wantError(t, c.CreateIndex("Bad", nil), 400, "invalid_index_name_exception")
	wantError(t, c.CreateIndex("_bad", nil), 400, "invalid_index_name_exception")
	wantError(t, c.CreateIndex("x", []byte(`{"mappings":{"properties":{"a":{"type":"nope"}}}}`)), 400, "mapper_parsing_exception")
	wantError(t, c.CreateIndex("x", []byte(`{"settings":{"number_of_shards":0}}`)), 400, "illegal_argument_exception")
	wantError(t, c.CreateIndex("x", []byte(`{"aliases":{"y":{}}}`)), 501, "unsupported_operation_exception")

	if c.IndexExists("x") {
		t.Fatal("a rejected index was created")
	}

	wantError(t, c.PutMapping("i", []byte(`{"properties":{"a":{"type":"long"}}}`), ResolveOptions{}), 400, "illegal_argument_exception")

	if err := c.PutMapping("i", []byte(`{"properties":{"b":{"type":"long"}}}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	wantError(t, c.PutSettings("i", []byte(`{"number_of_shards":3}`), ResolveOptions{}), 400, "illegal_argument_exception")

	h, _ := c.Health("")
	if h.Status != "yellow" || h.ActivePrimaryShards != 2 || h.ActiveShards != 4 || h.UnassignedShards != 2 {
		t.Fatalf("health = %+v", h)
	}

	if err := c.PutSettings("i", []byte(`{"index":{"number_of_replicas":1}}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	if h, _ = c.Health(""); h.Status != "green" || h.ActiveShardsPercent != 100 {
		t.Fatalf("health = %+v", h)
	}

	mustIndex(t, c, "def", "")

	rows, _ := c.CatIndices("def")
	if len(rows) != 1 || rows[0].Shards != 5 || rows[0].Replicas != 1 {
		t.Fatalf("default shards = %+v", rows)
	}

	wantError(t, c.DeleteIndex("nope", ResolveOptions{}), 404, "index_not_found_exception")

	if err := c.DeleteIndex("d*,i", ResolveOptions{}); err != nil || c.Stats().Documents != 0 || c.IndexExists("i") {
		t.Fatalf("delete: %v", err)
	}
}

func TestBulk(t *testing.T) {
	c, _ := newTestCluster(t)
	body := `{"index":{"_id":"1"}}
{"a":1}
{"create":{"_id":"1"}}
{"a":2}
{"update":{"_id":"1"}}
{"doc":{"b":2}}
{"delete":{"_id":"9","_index":"other"}}
{"index":{}}
{"a":"not a number"}
{"delete":{"_id":"1"}}
`

	res, err := c.Bulk("i", []byte(body))
	if err != nil {
		t.Fatal(err)
	}

	var statuses []string

	raw, _ := json.Marshal(res)

	var out struct {
		Errors bool
		Items  []map[string]struct{ Status int }
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}

	for _, it := range out.Items {
		for op, v := range it {
			statuses = append(statuses, fmt.Sprint(op, v.Status))
		}
	}

	if got := strings.Join(statuses, " "); !out.Errors || got != "index201 create409 update200 delete404 index400 delete200" {
		t.Fatalf("bulk = %s\n%s", got, raw)
	}

	for bad, typ := range map[string]string{
		"": "parse_exception", `{"index":{"_id":"1"}}` + "\n{}": "illegal_argument_exception",
		"{\"index\":{}}\n": "illegal_argument_exception", "{\"frob\":{}}\n{}\n": "illegal_argument_exception",
		"{\"delete\":{}}\n": "action_request_validation_exception",
	} {
		_, err := c.Bulk("i", []byte(bad))
		wantError(t, err, 400, typ)
	}
}

func TestDeleteByQuery(t *testing.T) {
	c := seedBooks(t)

	res, err := c.DeleteByQuery("i", []byte(`{"query":{"range":{"n":{"gte":5}}}}`), ResolveOptions{})
	if err != nil || res.Deleted != 2 || c.Stats().Documents != 2 {
		t.Fatalf("delete by query = %+v, %v", res, err)
	}

	_, err = c.DeleteByQuery("i", nil, ResolveOptions{})
	wantError(t, err, 400, "action_request_validation_exception")
}

func TestSnapshotRoundTrip(t *testing.T) {
	c := seedBooks(t)
	mustIndex(t, c, "late", `{"mappings":{"dynamic":false}}`)
	put(t, c, "late", "old", `{"x":"words","y":"unparsable"}`)

	if err := c.PutMapping("late", []byte(`{"dynamic":"strict","properties":{"x":{"type":"text"},"y":{"type":"long"}}}`),
		ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	put(t, c, "late", "new", `{"x":"words"}`)
	_, _ = c.DeleteDocument("i", "3", WriteOptions{})

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	back, _ := newTestCluster(t)
	if err := back.Restore(raw); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{
		`{"query":{"match":{"title":"quick fox"}}}`, `{"query":{"match":{"x":"words"}}}`, `{"sort":[{"n":{"order":"asc","unmapped_type":"long"}}]}`,
	} {
		a, errA := c.Search("", []byte(q), ResolveOptions{})
		b, errB := back.Search("", []byte(q), ResolveOptions{})

		if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s after restore = %+v (%v), want %+v (%v)", q, b, errB, a, errA)
		}
	}

	p := IndexParts{Settings: true, Mappings: true}
	a, _ := c.GetIndex("", p, ResolveOptions{})
	b, _ := back.GetIndex("", p, ResolveOptions{})

	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)

	if string(ja) != string(jb) {
		t.Errorf("indexes after restore = %s\nwant %s", jb, ja)
	}

	if r := put(t, back, "i", "3", `{}`); r.Version != 3 {
		t.Errorf("version after restore = %d, want 3", r.Version)
	}

	again, _ := back.Snapshot()
	if len(again) == 0 {
		t.Error("empty second snapshot")
	}
}

func TestConcurrentUse(t *testing.T) {
	c, _ := newTestCluster(t)

	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 30 {
				_, _ = c.IndexDocument("i", fmt.Sprint(w, "-", i), []byte(fmt.Sprintf(`{"f%d":%d,"t":"hello"}`, w, i)), WriteOptions{})
				_, _ = c.Search("i", []byte(`{"query":{"match":{"t":"hello"}}}`), ResolveOptions{})
				_, _ = c.GetIndex("i", IndexParts{Mappings: true, Settings: true}, ResolveOptions{})
				_, _ = c.Snapshot()
			}
		})
	}

	wg.Wait()

	if n := c.Stats().Documents; n != 240 {
		t.Fatalf("documents = %d, want 240", n)
	}
}

func TestTokensAndDates(t *testing.T) {
	for in, want := range map[string]string{
		"Hello, World!": "hello world", "it's 3.14 e-mail foo_bar": "it's 3.14 e mail foo_bar", "": "", "日本": "日 本",
	} {
		if got := strings.Join(analyze("", in), " "); got != want {
			t.Errorf("analyze(%q) = %q, want %q", in, got, want)
		}
	}

	for expr, want := range map[string]string{
		"now": "2026-03-15T12:00:00Z", "now-1d/d": "2026-03-14T00:00:00Z", "2024-02||+1M": "2024-03-01T00:00:00Z", "2024": "2024-01-01T00:00:00Z",
	} {
		ms, ok := resolveDate(expr, defaultDateFormat, testNow, false)
		if got := time.UnixMilli(ms).UTC().Format(time.RFC3339); !ok || got != want {
			t.Errorf("resolveDate(%s) = %s %v, want %s", expr, got, ok, want)
		}
	}

	if ms, _ := resolveDate("2024", defaultDateFormat, testNow, true); time.UnixMilli(ms).UTC().Year() != 2024 || time.UnixMilli(ms+1).UTC().Year() != 2025 {
		t.Errorf("rounding 2024 up = %d", ms)
	}
}
