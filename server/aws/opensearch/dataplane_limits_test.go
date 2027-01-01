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
