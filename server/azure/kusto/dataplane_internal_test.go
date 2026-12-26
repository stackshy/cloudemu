package kusto

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	kustoprov "github.com/stackshy/cloudemu/v2/providers/azure/kusto"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func TestClusterFromHost(t *testing.T) {
	cases := map[string]string{
		"":                defaultCluster,
		"127.0.0.1:54321": defaultCluster,
		"localhost":       defaultCluster,
		"testadxcluster.eastus.kusto.windows.net":        "testadxcluster.eastus",
		"TestAdx.eastus.kusto.windows.net":               "testadx.eastus",
		"ingest-testadxcluster.eastus.kusto.windows.net": "testadxcluster.eastus",
		"testadxcluster.westus.kusto.windows.net":        "testadxcluster.westus",
		"cluster1.kusto.windows.net:443":                 "cluster1",
	}

	for host, want := range cases {
		if got := clusterFromHost(host); got != want {
			t.Errorf("clusterFromHost(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestEncodeV1(t *testing.T) {
	tables := []driver.Table{{
		Columns: []driver.Column{{Name: "id", Type: driver.TypeLong}, {Name: "name", Type: driver.TypeString}},
		Rows:    [][]any{{int64(1), "a"}},
	}}

	out := encodeV1(tables)
	if len(out.Tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(out.Tables))
	}

	tbl := out.Tables[0]
	if tbl.TableName != "Table_0" {
		t.Errorf("TableName = %q, want Table_0", tbl.TableName)
	}

	if tbl.Columns[0].DataType != "Int64" || tbl.Columns[0].ColumnType != "long" {
		t.Errorf("column 0 = %+v, want Int64/long", tbl.Columns[0])
	}
}

func TestEncodeV1EmptyRows(t *testing.T) {
	out := encodeV1([]driver.Table{{Columns: []driver.Column{{Name: "x", Type: driver.TypeLong}}}})
	if out.Tables[0].Rows == nil {
		t.Fatal("empty Rows must encode as [], not null")
	}
}

// TestDataPlaneSeparatesRegions checks that same-named clusters in two regions
// keep their own tables: their query hosts differ only in the region label.
func TestDataPlaneSeparatesRegions(t *testing.T) {
	h := NewDataPlane(kustoprov.New(config.NewOptions()))

	mgmt := func(host, csl string) (int, string) {
		body := strings.NewReader(`{"db":"db1","csl":"` + csl + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/rest/mgmt", body)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		return rec.Code, rec.Body.String()
	}

	if code, out := mgmt("adx.eastus.kusto.windows.net", ".create table Events (id:string)"); code != http.StatusOK {
		t.Fatalf("create in eastus = %d %s", code, out)
	}

	if code, out := mgmt("ingest-adx.eastus.kusto.windows.net", ".create table Events (id:string)"); code == http.StatusOK {
		t.Fatalf("ingest host of the same cluster must see the table, create again = %d %s", code, out)
	}

	if code, out := mgmt("adx.westus.kusto.windows.net", ".create table Events (id:string)"); code != http.StatusOK {
		t.Fatalf("create in westus = %d %s, want a separate table set", code, out)
	}
}
