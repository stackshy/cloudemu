package appinsights_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestAPIKeysLifecycle(t *testing.T) {
	ts := newServer(t)

	if _, code := do(t, ts, http.MethodPut, componentURL(ts, "rg-ai", "c1"),
		map[string]any{"location": "eastus", "kind": "web", "properties": map[string]any{"Application_Type": "web"}}); code != http.StatusOK {
		t.Fatalf("PUT component = %d", code)
	}

	cid := "/subscriptions/" + subID + "/resourceGroups/rg-ai/providers/Microsoft.Insights/components/c1"
	keys := ts.URL + cid + "/ApiKeys?api-version=2015-05-01"

	if _, code := do(t, ts, http.MethodPost, keys, map[string]any{"name": "k0"}); code != http.StatusBadRequest {
		t.Fatalf("POST with no permission = %d, want 400", code)
	}

	if _, code := do(t, ts, http.MethodPost, keys, map[string]any{
		"name": "k0", "linkedReadProperties": []string{"/subscriptions/other/components/x/api"},
	}); code != http.StatusBadRequest {
		t.Fatalf("POST with foreign property = %d, want 400", code)
	}

	created, code := do(t, ts, http.MethodPost, keys, map[string]any{
		"name": "k1", "linkedReadProperties": []string{cid + "/api", cid + "/draft"},
	})
	secret, _ := created["apiKey"].(string)

	if code != http.StatusOK || len(secret) == 0 || !strings.HasPrefix(created["id"].(string), cid+"/apikeys/") {
		t.Fatalf("POST = %d %v", code, created)
	}

	list, code := do(t, ts, http.MethodGet, keys, nil)
	value, _ := list["value"].([]any)

	if code != http.StatusOK || len(value) != 1 {
		t.Fatalf("list = %d %v", code, list)
	}

	if _, has := value[0].(map[string]any)["apiKey"]; has {
		t.Fatal("list exposes the secret")
	}

	keyURL := ts.URL + created["id"].(string) + "?api-version=2015-05-01"

	if got, code := do(t, ts, http.MethodGet, keyURL, nil); code != http.StatusOK || got["name"] != "k1" {
		t.Fatalf("GET key = %d %v", code, got)
	}

	// A PUT of the component keeps its keys.
	do(t, ts, http.MethodPut, componentURL(ts, "rg-ai", "c1"),
		map[string]any{"location": "eastus", "kind": "web", "properties": map[string]any{"Application_Type": "web"}})

	if deleted, code := do(t, ts, http.MethodDelete, keyURL, nil); code != http.StatusOK || deleted["name"] != "k1" {
		t.Fatalf("DELETE key = %d %v", code, deleted)
	}

	if _, code := do(t, ts, http.MethodGet, keyURL, nil); code != http.StatusNotFound {
		t.Fatalf("GET deleted key = %d, want 404", code)
	}

	missing := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg-ai/providers/Microsoft.Insights/components/nope/ApiKeys?api-version=2015-05-01"
	if _, code := do(t, ts, http.MethodGet, missing, nil); code != http.StatusNotFound {
		t.Fatalf("list on missing component = %d, want 404", code)
	}
}
