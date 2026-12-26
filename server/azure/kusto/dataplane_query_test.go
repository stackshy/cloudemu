package kusto_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-kusto-go/kusto"
	"github.com/Azure/azure-kusto-go/kusto/kql"
)

// TestSDKKustoIngestInline ingests rows with the real client's Mgmt and reads
// them with its Query.
func TestSDKKustoIngestInline(t *testing.T) {
	ctx := context.Background()
	client := newDataClient(t, newServer(t))

	for _, command := range []string{
		".create table Events (id:long, name:string, ts:datetime)",
		".ingest inline into table Events <| 1,first,2026-03-01T10:00:00Z\n2,second,",
	} {
		it, err := client.Mgmt(ctx, dataDB, kql.New("").AddUnsafe(command))
		collectRows(t, it, err)
	}

	it, err := client.Query(ctx, dataDB, kusto.NewStmt("Events"))

	cols, rows := collectRows(t, it, err)
	if strings.Join(cols, ",") != "id,name,ts" || len(rows) != 2 {
		t.Fatalf("Events = %v %v, want two rows of id,name,ts", cols, rows)
	}

	if rows[0][0] != "1" || rows[0][1] != "first" || !strings.HasPrefix(rows[0][2], "2026-03-01") || rows[1][1] != "second" {
		t.Fatalf("Events rows = %v", rows)
	}

	if _, err := client.Query(ctx, dataDB, kusto.NewStmt("Missing")); err == nil || !strings.Contains(err.Error(), "SEM0100") {
		t.Fatalf("query of a missing table = %v, want SEM0100", err)
	}
}

// TestKustoQueryV1 reads a table over the v1 endpoint.
func TestKustoQueryV1(t *testing.T) {
	ts := newServer(t)
	token := testUserToken(t)

	post(t, ts, token, ".create table T (a:long)")
	post(t, ts, token, ".ingest inline into table T <| 5")

	body, err := json.Marshal(map[string]string{"db": dataDB, "csl": "T"})
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/v1/rest/query", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var got struct {
		Tables []struct{ Rows [][]any }
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if resp.StatusCode != http.StatusOK || len(got.Tables) != 1 || len(got.Tables[0].Rows) != 1 || got.Tables[0].Rows[0][0] != 5.0 {
		t.Fatalf("v1 query = %d %+v, want one row holding 5", resp.StatusCode, got)
	}
}
