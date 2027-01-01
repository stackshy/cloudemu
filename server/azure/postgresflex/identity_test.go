package postgresflex_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestPostgresFlexManagedIdentityRoundTrip(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{PostgresFlex: cloudP.PostgresFlex}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, "rg-1")

	base := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg-1/providers/Microsoft.DBforPostgreSQL/flexibleServers"
	call := func(method, name, body string) map[string]any {
		t.Helper()

		req, err := http.NewRequestWithContext(context.Background(), method, base+name+"?api-version=2024-08-01", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("%s %s: status %d: %s", method, name, resp.StatusCode, data)
		}

		var out map[string]any
		if len(data) > 0 {
			if err := json.Unmarshal(data, &out); err != nil {
				t.Fatal(err)
			}
		}

		return out
	}
	check := func(label string, got, want any) {
		t.Helper()

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: identity = %#v, want %#v", label, got, want)
		}
	}

	const userID = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.ManagedIdentity/userAssignedIdentities/u"
	created := call(http.MethodPut, "/pg2",
		`{"location":"eastus","identity":{"type":"UserAssigned","userAssignedIdentities":{"`+userID+`":{}}},`+
			`"properties":{"administratorLogin":"a","administratorLoginPassword":"P@ssw0rd1234"}}`)["identity"]
	first, ok := created.(map[string]any)
	if !ok {
		t.Fatalf("create: expected an identity, got %#v", created)
	}

	check("create type", first["type"], "UserAssigned")

	users, ok := first["userAssignedIdentities"].(map[string]any)
	if !ok || len(users) != 1 {
		t.Fatalf("create: user assigned identities = %#v", first["userAssignedIdentities"])
	}

	user, ok := users[userID].(map[string]any)
	if !ok {
		t.Fatalf("create: missing user assigned identity %s", userID)
	}

	for _, key := range []string{"principalId", "clientId"} {
		if value, _ := user[key].(string); value == "" {
			t.Fatalf("create: user assigned identity has no %s: %#v", key, user)
		}
	}

	check("get", call(http.MethodGet, "/pg2", "")["identity"], created)

	list := call(http.MethodGet, "", "")["value"].([]any)
	if len(list) != 1 {
		t.Fatalf("list has %d servers, want 1", len(list))
	}

	check("list", list[0].(map[string]any)["identity"], created)

	call(http.MethodPatch, "/pg2", `{"tags":{"env":"test"}}`)
	check("unrelated patch", call(http.MethodGet, "/pg2", "")["identity"], created)

	patched := call(http.MethodPatch, "/pg2", `{"identity":{"type":"SystemAssigned"}}`)["identity"]
	system, ok := patched.(map[string]any)
	if !ok {
		t.Fatalf("patch: expected an identity, got %#v", patched)
	}

	check("patch type", system["type"], "SystemAssigned")

	for _, key := range []string{"principalId", "tenantId"} {
		if value, _ := system[key].(string); value == "" {
			t.Fatalf("patch: system identity has no %s: %#v", key, system)
		}
	}

	check("get after patch", call(http.MethodGet, "/pg2", "")["identity"], patched)

	call(http.MethodPatch, "/pg2", `{"identity":{"type":"None"}}`)
	check("removed identity", call(http.MethodGet, "/pg2", "")["identity"], nil)

	call(http.MethodPut, "/plain", `{"location":"eastus","properties":{"version":"16"}}`)
	check("no identity", call(http.MethodGet, "/plain", "")["identity"], nil)
}
