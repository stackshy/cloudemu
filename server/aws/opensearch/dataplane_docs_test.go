package opensearch_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/recorder"
)

func TestDataPlaneMultiGet(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/books/_doc/1", `{"title":"Go","year":2015}`, 201)

	d.want("POST", "/_mget", `{"docs":[{"_index":"books","_id":"1","_source":["year"]},{"_index":"books","_id":"zz"},{"_index":"nope","_id":"1"}]}`, 200,
		`"_source":{"year":2015}`, `{"_index":"books","_id":"zz","found":false}`,
		`"root_cause":[{"index":"nope","index_uuid":"_na_","reason":"no such index [nope]"`, `"type":"index_not_found_exception"`)
	d.want("GET", "/books/_mget?_source=false", `{"ids":[1]}`, 200, `{"docs":[{"_index":"books","_id":"1","_version":1,"_seq_no":0,"_primary_term":1,"found":true}]}`)

	const invalid = "action_request_validation_exception"

	d.want("POST", "/books/_mget", `{"ids":[]}`, 400, invalid, "no documents to get")
	d.want("POST", "/_mget", `{"docs":[{"_id":"1"}]}`, 400, invalid, "index and id are required")
	d.want("POST", "/_mget", "", 400, "parsing_exception")
	d.want("POST", "/books/_mget", `{"ids":["1"],"x":1}`, 501, "unsupported_operation_exception")
	d.want("POST", "/books/_mget", `{"docs":[{"_index":"","_id":"1","_type":"_doc"}]}`, 200, `"found":true`)

	for _, key := range []string{"routing", "stored_fields"} {
		d.want("POST", "/books/_mget", `{"docs":[{"_id":"1"},{"_id":"1","`+key+`":"x"}]}`, 501, "unsupported_operation_exception", key)
	}
}

// TestDataPlaneRefusesInvalidUTF8 checks that no write stores a document that
// is not UTF-8 text.
func TestDataPlaneRefusesInvalidUTF8(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/i/_doc/1", `{"t":"café é"}`, 201)

	const bad = "{\"t\":\"\xff\xfe <a&b>\"}"

	d.want("PUT", "/i/_doc/2", bad, 400, "mapper_parsing_exception", "json_parse_exception", "Invalid UTF-8")
	d.want("POST", "/i/_update/1", `{"doc":`+bad+`}`, 400, "Invalid UTF-8")
	d.want("POST", "/i/_bulk", `{"index":{"_id":"3"}}`+"\n"+bad+"\n", 200, `"errors":true`, `"status":400`, "Invalid UTF-8")
	d.want("GET", "/i/_doc/2", "", 404)
	d.want("GET", "/i/_doc/3", "", 404)
}

func TestDataPlaneBulkItems(t *testing.T) {
	d := newDataPlane(t)
	body := `{"index":{"_id":"1"}}
{"a":1}
{"create":{"_id":"1"}}
{"a":2}
{"delete":{"_id":"9","_index":"other"}}
{"index":{}}
{"a":"not a number"}
{"delete":{"_id":"9"}}
`
	d.want("POST", "/i/_bulk", body, 200, `{"took":0,"errors":true,"items":[`, `"status":201}}`,
		`{"create":{"_id":"1","_index":"i","error":{"index":"i"`, `"type":"version_conflict_engine_exception"},"status":409}}`,
		`"type":"index_not_found_exception"},"status":404}}`, `{"index":{"_id":null,"_index":"i","error":{"caused_by":{`,
		`"result":"not_found"`, `"status":404}}]}`)
}

// The error of a shard is inside the one of the search phase.
func TestDataPlaneShardErrorBody(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/i", `{"mappings":{"properties":{"tag":{"type":"keyword"}}}}`, 200)

	clauses := make([]string, 600)
	for i := range clauses {
		clauses[i] = fmt.Sprintf(`{"bool":{"must":[{"term":{"tag":"a%d"}},{"term":{"tag":"b"}}]}}`, i)
	}

	cause := `{"reason":"Query contains too many nested clauses; maxClauseCount is set to 1024","type":"too_many_nested_clauses"}`
	want := `{"error":{"failed_shards":[{"index":"i","reason":` + cause + `,"shard":0}],"grouped":true,"phase":"query",` +
		`"reason":"all shards failed","root_cause":[` + cause + `],"type":"search_phase_execution_exception"},"status":500}`

	status, got := d.do("POST", "/i/_count", `{"query":{"bool":{"should":[`+strings.Join(clauses, ",")+`]}}}`)
	if status != 500 || got != want {
		t.Fatalf("%d, body = %s\nwant   500 %s", status, got, want)
	}
}

// One request is one call to the provider, which counts it, whatever the answer.
func TestDataPlaneRequestIsOneCall(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	rec := recorder.New(clock)
	d := newDataPlane(t, config.WithClock(clock), config.WithInterceptors(rec))

	for _, tt := range []struct {
		method, path, body string
		status             int
		op                 string
	}{
		{"GET", "/", "", 200, "GetClusterInfo"},
		{"PUT", "/i/_doc/1", `{"a":1}`, 201, "IndexDocument"},
		{"PUT", "/i/_doc/1?if_seq_no=x", `{"a":1}`, 400, "RefuseRequest"},
		{"GET", "/i/_doc/1", "", 200, "GetDocument"},
		{"GET", "/i/_source/zz", "", 404, "GetDocumentSource"},
		{"POST", "/i/_mget", `{"ids":["1","2","3"]}`, 200, "MultiGetDocuments"},
		{"POST", "/i/_search", `{}`, 200, "SearchDocuments"},
		{"POST", "/i/_search", `{"aggs":{}}`, 501, "SearchDocuments"},
		{"GET", "/_cluster/health?wait_for_status=green", "", 408, "GetClusterHealth"},
		{"HEAD", "/nope", "", 404, "IndexesExist"},
		{"GET", "/_cat/indices?h=nope", "", 501, "RefuseRequest"},
		{"POST", "/_msearch", "", 501, "RefuseRequest"},
		{"PATCH", "/i", "", 405, "RefuseRequest"},
	} {
		rec.Reset()
		d.want(tt.method, tt.path, tt.body, tt.status)

		if calls := rec.Calls(); len(calls) != 1 || calls[0].Operation != tt.op {
			t.Errorf("%s %s made the calls %+v, want one %s", tt.method, tt.path, calls, tt.op)
		}
	}
}

// A domain that serves no requests answers for itself, also a request the
// cluster would refuse.
func TestDataPlaneRefusalNeedsADomain(t *testing.T) {
	d := newDataPlane(t)

	send := func(domain string) (int, string, string) {
		req, _ := http.NewRequest(http.MethodPatch, d.url+"/_opensearch/us-east-1/"+domain+"/i", http.NoBody)
		status, body, header := d.send(req)

		return status, body, header.Get("Allow")
	}

	if status, body, allow := send("shop"); status != 405 || allow != "DELETE,GET,HEAD,PUT" || !strings.Contains(body, `"status":405`) {
		t.Errorf("wrong method = %d %s, Allow %q", status, body, allow)
	}

	if status, body, allow := send("nosuch"); status != 404 || allow != "" || !strings.Contains(body, `"Message":`) {
		t.Errorf("wrong method on a missing domain = %d %s, Allow %q", status, body, allow)
	}
}

// A gzip body may not unpack to more than the payload limit.
func TestDataPlaneUnpackedLimit(t *testing.T) {
	d := newDataPlane(t)

	var body bytes.Buffer

	zw := gzip.NewWriter(&body)
	zeros := make([]byte, 1<<20)

	for range 101 {
		_, _ = zw.Write(zeros)
	}

	_ = zw.Close()

	req, _ := http.NewRequest(http.MethodPut, d.url+"/_opensearch/us-east-1/shop/i/_doc/1", &body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")

	if status, out, _ := d.send(req); status != 413 || !strings.Contains(out, "exceeded the limit") {
		t.Fatalf("101 MiB of zeros = %d %.200s, want 413", status, out)
	}

	d.want("HEAD", "/i", "", 404)
}

// A created document names its path below the endpoint the request used.
func TestDataPlaneLocation(t *testing.T) {
	d := newDataPlane(t)

	for _, tt := range []struct{ host, base string }{{d.endpoint, ""}, {"", "/_opensearch/us-east-1/shop"}} {
		req, _ := http.NewRequest(http.MethodPost, d.url+tt.base+"/i/_doc", strings.NewReader(`{"a":1}`))
		req.Host = tt.host
		req.Header.Set("Content-Type", "application/json")

		status, body, header := d.send(req)

		location := header.Get("Location")
		if status != 201 || !strings.HasPrefix(location, tt.base+"/i/_doc/") {
			t.Fatalf("host %q: %d %s, Location %q", tt.host, status, body, location)
		}

		follow, _ := http.NewRequest(http.MethodGet, d.url+location, http.NoBody)
		follow.Host = tt.host

		if status, body, _ := d.send(follow); status != 200 || !strings.Contains(body, `"found":true`) {
			t.Errorf("GET %s = %d %s", location, status, body)
		}
	}
}

func TestDataPlaneCatAsJSON(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/a", "", 200)
	d.want("PUT", "/b", "", 200)

	cat := func(query, accept string) string {
		req, _ := http.NewRequest(http.MethodGet, d.url+"/_cat/indices?h=index&s=index"+query, http.NoBody)
		req.Host = d.endpoint
		req.Header.Set("Accept", accept)

		_, body, _ := d.send(req)

		return body
	}

	const table, list = "a\nb\n", `[{"index":"a"},{"index":"b"}]`

	for _, tt := range []struct{ query, accept, want string }{
		{"", "*/*", table}, {"", "application/json; charset=utf-8", list}, {"&format=text", "application/json", table},
		{"&format=json", "text/plain", list}, {"&format=json&filter_path=nosuch", "", "[]"}, {"&format=json&filter_path=ind*", "", list},
	} {
		if got := cat(tt.query, tt.accept); got != tt.want {
			t.Errorf("%q with Accept %q = %q, want %q", tt.query, tt.accept, got, tt.want)
		}
	}
}

func TestDataPlaneWaitForActiveShards(t *testing.T) {
	d := newDataPlane(t)
	d.want("PUT", "/i/_doc/1?wait_for_active_shards=1", `{"a":1}`, 201)
	d.want("GET", "/i/_doc/1", "", 200, `"found":true`, `"_source":{"a":1}`)
	d.want("PUT", "/i/_doc/2?wait_for_active_shards=2", `{}`, 501, "wait_for_active_shards=2")
	d.want("GET", "/i/_doc/2", "", 404)
}

// A write that waits for shard copies is refused before it changes anything.
func TestDataPlaneWaitForAllShards(t *testing.T) {
	const all = "wait_for_active_shards=all"

	d := newDataPlane(t)
	d.want("PUT", "/i/_doc/1", `{}`, 201)

	for _, tt := range []struct{ method, path, body string }{
		{"PUT", "/new?", ""}, {"PUT", "/i/_doc/1?", `{"a":1}`}, {"POST", "/i/_update/1?", `{"doc":{"a":1}}`}, {"DELETE", "/i/_doc/1?", ""},
		{"POST", "/_bulk?", `{"delete":{"_index":"i","_id":"1"}}` + "\n"}, {"POST", "/i/_delete_by_query?", `{"query":{"match_all":{}}}`},
	} {
		d.want(tt.method, tt.path+all, tt.body, 501, all)
	}

	d.want("GET", "/i/_source/1", "", 200, "{}")
	d.want("HEAD", "/new", "", 404)
}
