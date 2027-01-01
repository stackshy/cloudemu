package gcp_test

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestHugePageSizeWithAToken: a page size near the largest int together with a
// page token answers the rest of the list instead of dropping the connection.
func TestHugePageSizeWithAToken(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo", "other", "third"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	huge := strconv.Itoa(math.MaxInt)
	second := base64.StdEncoding.EncodeToString([]byte("1"))

	for _, zone := range []string{"one", "two"} {
		if code, body := do(t, ts, http.MethodPost, "/dns/v1/projects/demo/managedZones",
			`{"name":"`+zone+`","dnsName":"`+zone+`.test.","description":"d"}`); code != http.StatusOK {
			t.Fatalf("create zone: %d %v", code, body)
		}
	}

	for path, want := range map[string]struct {
		field string
		items int
	}{
		// The default project is in the list too.
		"/v1/projects?pageSize=" + huge + "&pageToken=1":                                 {field: "projects", items: 3},
		"/dns/v1/projects/demo/managedZones?maxResults=" + huge + "&pageToken=" + second: {field: "managedZones", items: 1},
	} {
		code, body := do(t, ts, http.MethodGet, path, "")

		var out map[string]any
		if err := json.Unmarshal([]byte(body), &out); err != nil || code != http.StatusOK {
			t.Errorf("GET %s: %d %s %v", path, code, body, err)
			continue
		}

		items, _ := out[want.field].([]any)
		if len(items) != want.items || out["nextPageToken"] != nil {
			t.Errorf("GET %s = %s, want %d %s and no next page", path, body, want.items, want.field)
		}
	}
}
