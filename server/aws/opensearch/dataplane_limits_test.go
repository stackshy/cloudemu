package opensearch_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestSearchTimeoutParameter(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/i/_doc/1", `{"a":1}`, http.StatusCreated)
	d.want(http.MethodGet, "/i/_search?timeout=5s", "", http.StatusOK, `"_id":"1"`)
	d.want(http.MethodGet, "/i/_search?timeout=banana", "", http.StatusBadRequest, "failed to parse setting [timeout] with value [banana]")
	d.want(http.MethodGet, "/i/_search?timeout=banana", `{"timeout":"5s"}`, http.StatusBadRequest, "[banana]")
}

func TestSearchNumberLimits(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/i", `{"mappings":{"properties":{"n":{"type":"long"},"z":{"type":"double"},
		"k":{"type":"keyword","index":false,"doc_values":false}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/i/_doc/1", `{"z":-0.0,"k":"x"}`, http.StatusCreated)

	const hit, none = `"_id":"1"`, `"hits":[]`

	for _, tt := range []struct {
		body   string
		status int
		want   string
	}{
		{`{"query":{"match_all":{"boost":0.7}},"min_score":0.7}`, http.StatusOK, hit},
		{`{"query":{"match_all":{"boost":1e100}}}`, http.StatusBadRequest, "parsing_exception"},
		{`{"query":{"exists":{"field":"k"}}}`, http.StatusOK, none},
		{`{"query":{"term":{"z":0.0}}}`, http.StatusOK, none},
		{`{"sort":["z"]}`, http.StatusOK, `"sort":[-0.0]`},
		{`{"sort":["n"]}`, http.StatusOK, `"sort":[9223372036854775807]`},
		{`{"sort":["n"],"search_after":[9223372036854775807]}`, http.StatusOK, none},
		{`{"sort":[{"q":{"unmapped_type":"double"}}]}`, http.StatusOK, `"sort":["Infinity"]`},
		{`{"sort":[{"q":{"unmapped_type":"banana"}}]}`, http.StatusBadRequest, "No mapper found for type [banana]"},
	} {
		d.want(http.MethodPost, "/i/_search", tt.body, tt.status, tt.want)
	}
}

// The cursor of a whole number does not skip one that is equal to it as a double.
func TestSearchAfterAcrossNumberTypes(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/a", `{"mappings":{"properties":{"n":{"type":"long"},"id":{"type":"long"}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/b", `{"mappings":{"properties":{"n":{"type":"double"},"id":{"type":"long"}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/a/_doc/big", `{"n":9007199254740993,"id":1}`, http.StatusCreated)
	d.want(http.MethodPut, "/a/_doc/small", `{"n":9007199254740992,"id":2}`, http.StatusCreated)
	d.want(http.MethodPut, "/b/_doc/missing", `{"id":3}`, http.StatusCreated)

	d.want(http.MethodPost, "/a,b/_search", `{"size":1,"sort":["n","id"]}`, http.StatusOK,
		`"_id":"big"`, `"sort":[9007199254740993,1]`)
	d.want(http.MethodPost, "/a,b/_search", `{"size":1,"sort":["n","id"],"search_after":[9007199254740993,1]}`, http.StatusOK,
		`"_id":"small"`, `"sort":[9007199254740992,2]`)
	d.want(http.MethodPost, "/a,b/_search", `{"size":1,"sort":["n","id"],"search_after":[9007199254740992,2]}`, http.StatusOK,
		`"_id":"missing"`, `"sort":["Infinity",3]`)
}

// Each index reads a cursor as its own type, also that of an unmapped field.
func TestSearchAfterReadsTheTypeOfEachIndex(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/a", `{"mappings":{"properties":{"f":{"type":"float"},"t":{"type":"date","format":"epoch_second"}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/b", `{"mappings":{"properties":{"t":{"type":"double"}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/a/_doc/1", `{"f":0.1,"t":"1","id":1}`, http.StatusCreated)
	d.want(http.MethodPut, "/b/_doc/2", `{"id":2}`, http.StatusCreated)

	for _, body := range []string{
		`{"sort":[{"f":{"unmapped_type":"float"}},"id"],"search_after":[0.1,1]}`,
		`{"sort":["t","id"],"search_after":["1",1]}`,
	} {
		d.want(http.MethodPost, "/a,b/_search?filter_path=hits.hits._id", body, http.StatusOK, `{"hits":{"hits":[{"_id":"2"}]}}`)
	}
}

// An index whose shards fail is reported, and the others answer.
func TestPartialSearchResults(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/a", `{"mappings":{"properties":{"n":{"type":"long"}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/b", `{"mappings":{"properties":{"n":{"type":"keyword"}}}}`, http.StatusOK)
	d.want(http.MethodPut, "/b/_doc/1", `{"n":"abc"}`, http.StatusCreated)

	const query = `{"query":{"term":{"n":"abc"}}}`

	shards := []string{`"total":10,"successful":5,"skipped":0,"failed":5,"failures":[{"shard":0,"index":"a","reason":{"index":"a",`, `"type":"query_shard_exception"`}

	d.want(http.MethodPost, "/a,b/_search", query, http.StatusOK, append(shards, `"_id":"1"`)...)
	d.want(http.MethodPost, "/a,b/_count", query, http.StatusOK, append(shards, `"count":1`)...)
	d.want(http.MethodPost, "/a,b/_search?allow_partial_search_results=false", query, http.StatusBadRequest, `"reason":"Partial shards failure"`)
	d.want(http.MethodPost, "/a/_search", query, http.StatusBadRequest, `"reason":"all shards failed"`)
	d.want(http.MethodPost, "/a,b/_delete_by_query", query, http.StatusBadRequest, `"type":"query_shard_exception"`)
}

func TestIndexOptionsOfClusterAPIs(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/a", "", http.StatusOK)

	const red = `"status":"red","timed_out":true`

	d.want(http.MethodGet, "/_cluster/health/a", "", http.StatusOK, `"active_primary_shards":5`)
	d.want(http.MethodGet, "/_cluster/health/nope", "", http.StatusRequestTimeout, red)
	d.want(http.MethodGet, "/_cluster/health/a,nope", "", http.StatusRequestTimeout, red, `"active_primary_shards":5`)
	d.want(http.MethodGet, "/_cluster/health/a,nope?ignore_unavailable=false", "", http.StatusRequestTimeout, red, `"active_primary_shards":0`)
	d.want(http.MethodGet, "/_cluster/health/zz*?allow_no_indices=false", "", http.StatusOK, `"status":"red","timed_out":false`)

	d.want(http.MethodGet, "/_cat/indices/a,nope?h=index", "", http.StatusNotFound, "index_not_found_exception")
	d.want(http.MethodGet, "/_cat/indices/a,nope?h=index&ignore_unavailable=true", "", http.StatusOK, "a\n")
	d.want(http.MethodGet, "/_cat/indices/zz*?allow_no_indices=false", "", http.StatusNotFound, "index_not_found_exception")
}

func TestScrollSizeOfDeleteByQuery(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPost, "/_bulk", `{"index":{"_index":"i"}}`+"\n{}\n"+`{"index":{"_index":"i"}}`+"\n{}\n", http.StatusOK)

	const all = `{"query":{"match_all":{}}}`

	d.want(http.MethodPost, "/i/_delete_by_query?scroll_size=x", all, http.StatusBadRequest, "Failed to parse int parameter [scroll_size] with value [x]")
	d.want(http.MethodPost, "/i/_delete_by_query?scroll_size=0", all, http.StatusBadRequest, "action_request_validation_exception")
	d.want(http.MethodPost, "/i/_delete_by_query?scroll_size=10001", all, http.StatusBadRequest, "Batch size is too large")
	d.want(http.MethodPost, "/i/_delete_by_query?scroll_size=1", all, http.StatusOK, `"deleted":2,"batches":2`)
}

func TestValuesRefusedOverHTTP(t *testing.T) {
	d := newDataPlane(t)
	d.want(http.MethodPut, "/b", `{"mappings":{"properties":{"f":{"type":"text","index":"banana"}}}}`, http.StatusBadRequest,
		"mapper_parsing_exception", "Failed to parse value [banana] as only [true] or [false] are allowed.")
	d.want(http.MethodPut, "/i", `{"settings":{"index.max_terms_count":1,"index.mapping.depth.limit":1,"index.gc_deletes":"5m"}}`, http.StatusOK)
	d.want(http.MethodPut, "/i/_doc/1", `{"f":"foo"}`, http.StatusCreated)
	d.want(http.MethodPut, "/i/_doc/2", `{"o":{"f":"foo"}}`, http.StatusBadRequest, "due to object field [o]")
	d.want(http.MethodPost, "/i/_search", `{"query":{"terms":{"f":["foo","bar"]}}}`, http.StatusBadRequest, "[index.max_terms_count]")
	d.want(http.MethodPost, "/i/_delete_by_query", `{"query":{"match":{"f":{"query":["foo"]}}}}`, http.StatusBadRequest,
		"[match] unknown token [START_ARRAY] after [query]")
	d.want(http.MethodGet, "/i/_search?timeout=-2s", "", http.StatusBadRequest, "negative durations are not supported")

	long := strings.Repeat("x", 513)
	d.want(http.MethodPost, "/_bulk", `{"index":{"_index":"new","_id":"1"}}`+"\n{}\n"+`{"index":{"_index":"new","_id":"`+long+`"}}`+"\n{}\n",
		http.StatusBadRequest, "Validation Failed: 1: id [", "must be no longer than 512 bytes but was: 513")
	d.want(http.MethodHead, "/new", "", http.StatusNotFound)
}
