package opensearch_test

import (
	"net/http"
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
