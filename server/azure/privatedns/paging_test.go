package privatedns_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Record set lists honor $top and hand back a nextLink that continues them.
func TestRecordListTopAndNextLink(t *testing.T) {
	ts := newServer(t)
	zone := zonePath("page.internal")

	if code, _ := doJSON(t, ts, http.MethodPut, zone, map[string]any{"location": "global"}); code >= 300 {
		t.Fatalf("zone put = %d", code)
	}

	for i := range 4 {
		body := map[string]any{"properties": map[string]any{"ttl": 60, "aRecords": []any{map[string]any{"ipv4Address": "10.0.0.1"}}}}
		if code, _ := doJSON(t, ts, http.MethodPut, fmt.Sprintf("%s/A/h%d", zone, i), body); code >= 300 {
			t.Fatalf("record put = %d", code)
		}
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+zone+"/ALL"+apiVersion+"&$top=2", nil)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d, %v", resp.StatusCode, err)
	}

	items, _ := out["value"].([]any)
	next, _ := out["nextLink"].(string)

	if len(items) != 2 || !strings.Contains(next, "%24skip=2") {
		t.Fatalf("first page: %d items, nextLink %q", len(items), next)
	}
}
