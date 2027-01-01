package tablestorage_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// A POST with a JSON body is a Table insert only when something says so.
func TestInsertClaimOnBareHost(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{TableStorage: cloudP.TableStorage}))
	t.Cleanup(ts.Close)

	if err := cloudP.TableStorage.CreateTable(t.Context(), "known"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	post := func(path, header, value string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+path,
			strings.NewReader(`{"PartitionKey":"p","RowKey":"`+header+`r"}`))
		if err != nil {
			t.Fatalf("request: %v", err)
		}

		req.Header.Set("Content-Type", "application/json")

		if header != "" {
			req.Header.Set(header, value)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}

		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}

		return resp.StatusCode, string(body)
	}

	for _, tc := range []struct {
		name, path, header, value string
		want                      int
		body                      string
	}{
		{"not a table call", "/completions", "", "", http.StatusNotImplemented, "NotImplemented"},
		{"plain POST to a table that exists", "/known", "", "", http.StatusCreated, `"RowKey":"r"`},
		{"OData client, missing table", "/ghost", "DataServiceVersion", "3.0", http.StatusNotFound, "TableNotFound"},
	} {
		got, body := post(tc.path, tc.header, tc.value)
		if got != tc.want || !strings.Contains(body, tc.body) {
			t.Errorf("%s: got %d %s, want %d with %s", tc.name, got, body, tc.want, tc.body)
		}
	}

	if _, err := cloudP.TableStorage.GetEntity(t.Context(), "known", "p", "r"); err != nil {
		t.Errorf("the inserted entity: %v", err)
	}
}
