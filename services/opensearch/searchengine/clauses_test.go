package searchengine

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// list renders n clauses made by f as a JSON array.
func list(n int, f func(i int) string) string {
	out := make([]string, n)
	for i := range out {
		out[i] = f(i)
	}

	return "[" + strings.Join(out, ",") + "]"
}

func tagTerm(i int) string { return fmt.Sprintf(`{"term":{"tag":"t%d"}}`, i) }

func should(clauses string) string { return `{"bool":{"should":` + clauses + `}}` }

func TestClauseLimit(t *testing.T) {
	const (
		builder = "query_shard_exception"
		merged  = "too_many_clauses"
		nested  = "too_many_nested_clauses"
	)

	// pairs is a should list of n queries that hold two leaves each and are
	// not disjunctions, so they stay nested.
	pairs := func(n int, second string) string {
		return should(list(n, func(i int) string { return `{"bool":{"must":[` + tagTerm(i) + `,` + second + `]}}` }))
	}

	words := func(from, n int) string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("w%d", from+i)
		}

		return strings.Join(out, " ")
	}

	matches := func(n int, params string) string {
		return should(list(n, func(i int) string {
			return fmt.Sprintf(`{"match":{"title":{"query":"%s"%s}}}`, words(i*100, 100), params)
		}))
	}

	tests := []struct{ name, query, want string }{
		{"one list at the limit", should(list(1024, tagTerm)), ""},
		{"one list over it", should(list(1025, tagTerm)), builder},
		{"lists of one bool add up", `{"bool":{"filter":` + list(600, tagTerm) + `,"must_not":` + list(600, tagTerm) + `}}`, builder},
		{"nested disjunctions", should(list(100, func(i int) string {
			return should(list(100, func(j int) string { return fmt.Sprintf(`{"match":{"tag":"t%d"}}`, i*100+j) }))
		})), merged},
		{"disjunctions that fit", should(list(10, func(i int) string {
			return should(list(100, func(j int) string { return tagTerm(i*100 + j) }))
		})), ""},
		{"nested conjunctions", pairs(600, `{"term":{"n":1}}`), nested},
		{"nested at the limit", pairs(512, `{"term":{"n":1}}`), ""},
		{"terms is one clause", pairs(512, `{"terms":{"n":[1,2,3,4,5]}}`), ""},
		{"an unmapped field is no clause", should(list(600, func(i int) string {
			return `{"bool":{"filter":[` + tagTerm(i) + `],"should":[{"term":{"nosuch":1}}]}}`
		})), ""},
		{"repeated clauses count once", should(list(100, func(int) string { return should(list(100, func(int) string { return tagTerm(1) })) })), ""},
		{"match counts its terms", matches(11, ""), merged},
		{"match with and", matches(11, `,"operator":"and"`), nested},
		{"match that fits", matches(10, ""), ""},
		{"a malformed query comes first", `{"bool":{"must":[` + pairs(600, `{"term":{"n":1}}`) + `],"filter":{"nosuch":{}}}}`, "parsing_exception"},
	}

	c := seedBooks(t)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.Search("i", []byte(`{"query":`+tt.query+`}`), ResolveOptions{})

			var e *Error

			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tt.want != "" && (!errors.As(err, &e) || e.Type != tt.want):
				t.Fatalf("error = %v, want %s", err, tt.want)
			}
		})
	}

	// Lucene 8 has no limit on the whole query.
	c = c.WithProfile(&Profile{ClusterName: "1:d", EngineVersion: "OpenSearch_1.3", DataNodes: 1})

	if _, err := c.Search("i", []byte(`{"query":`+pairs(600, `{"term":{"n":1}}`)+`}`), ResolveOptions{}); err != nil {
		t.Fatalf("OpenSearch 1 refused a nested query: %v", err)
	}
}

func TestClauseLimitErrorBody(t *testing.T) {
	c := seedBooks(t)
	query := `{"query":` + should(list(600, func(i int) string {
		return `{"bool":{"must":[` + tagTerm(i) + `,{"term":{"n":1}}]}}`
	})) + `}`

	_, _, err := c.Count("i", []byte(query), ResolveOptions{})

	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v", err)
	}

	cause := `{"reason":"Query contains too many nested clauses; maxClauseCount is set to 1024","type":"too_many_nested_clauses"}`
	want := `{"error":{"failed_shards":[{"index":"i","reason":` + cause + `,"shard":0}],"grouped":true,"phase":"query",` +
		`"reason":"all shards failed","root_cause":[` + cause + `],"type":"search_phase_execution_exception"},"status":500}`

	if got := compactJSON(e.Body()); got != want {
		t.Fatalf("body = %s\nwant   %s", got, want)
	}
}
