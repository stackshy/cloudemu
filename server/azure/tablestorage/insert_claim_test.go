package tablestorage_test

import (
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

	post := func(path, header, value string) int {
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

		return resp.StatusCode
	}

	for _, tc := range []struct {
		name, path, header, value string
		want                      int
	}{
		{"not a table call", "/completions", "", "", http.StatusNotImplemented},
		{"plain POST to a table that exists", "/known", "", "", http.StatusCreated},
		{"OData client, missing table", "/ghost", "DataServiceVersion", "3.0", http.StatusNotFound},
		{"shared key, missing table", "/ghost", "Authorization", "SharedKey acct:c2ln", http.StatusNotFound},
	} {
		if got := post(tc.path, tc.header, tc.value); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}
