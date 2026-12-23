package cloudasset

import (
	"context"
	"testing"
)

func TestSearchQueryBooleans(t *testing.T) {
	results := []map[string]any{
		{"name": "web-1", "labels": map[string]string{"env": "prod"}},
		{"name": "db-1", "labels": map[string]string{}},
		{"name": "cache-1", "labels": map[string]string{"env": "dev"}},
	}

	for query, want := range map[string][]string{
		``:                          {"web-1", "db-1", "cache-1"},
		`web`:                       {"web-1"},
		`web OR db`:                 {"web-1", "db-1"},
		`NOT web`:                   {"db-1", "cache-1"},
		`web db`:                    {},
		`web AND labels.env=prod`:   {"web-1"},
		`(web OR db) NOT name:db`:   {"web-1"},
		`name:(web OR cache)`:       {"web-1", "cache-1"},
		`labels.env:*`:              {"web-1", "cache-1"},
		`name="db-1" OR name:"web"`: {"web-1", "db-1"},
	} {
		match, err := (&Handler{}).searchMatcher(context.Background(), query, "", nil)
		if err != nil {
			t.Fatalf("%q: %v", query, err)
		}

		got := filterResults(results, match)
		if len(got) != len(want) {
			t.Fatalf("%q = %v, want %v", query, got, want)
		}

		for i := range got {
			if got[i]["name"] != want[i] {
				t.Fatalf("%q = %v, want %v", query, got, want)
			}
		}
	}

	for _, query := range []string{`(web`, `web)`, `NOT`, `OR web`, `"web`} {
		if _, err := (&Handler{}).searchMatcher(context.Background(), query, "", nil); err == nil {
			t.Fatalf("%q: want a syntax error", query)
		}
	}
}
