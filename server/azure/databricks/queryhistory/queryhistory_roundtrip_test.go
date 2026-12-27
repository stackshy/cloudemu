package queryhistory_test

import (
	"context"
	"net/http/httptest"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/sql"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/queryhistory"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func newClient(t *testing.T, dp driver.QueryHistory) *databricks.WorkspaceClient {
	t.Helper()

	srv := server.MustNew(servetest.OpenGates("azure"), queryhistory.New(dp))

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	w, err := databricks.NewWorkspaceClient(&databricks.Config{
		Host:        ts.URL,
		Token:       "test-token",
		Credentials: config.PatCredentials{},
	})
	if err != nil {
		t.Fatalf("new workspace client: %v", err)
	}

	return w
}

// TestSDKQueryHistoryList pins issue #223: w.QueryHistory.List previously
// returned "no handler registered". It must now succeed (with an empty result,
// since the in-memory backend runs no queries).
func TestSDKQueryHistoryList(t *testing.T) {
	w := newClient(t, cloudemu.NewAzure().Databricks)

	res, err := w.QueryHistory.List(context.Background(), sql.ListQueryHistoryRequest{})
	if err != nil {
		t.Fatalf("QueryHistory.List: %v", err)
	}

	if len(res.Res) != 0 {
		t.Fatalf("got %d query-history entries, want 0", len(res.Res))
	}
}

type oneQuery struct{}

func (oneQuery) ListSQLQueries(context.Context, string) ([]driver.SQLQuery, error) {
	return []driver.SQLQuery{{ID: "q-1", WarehouseID: "wh-1", Text: "SELECT 1", Status: "FINISHED"}}, nil
}

// TestSDKQueryHistoryAnswersTheDriver: the handler answers what the provider
// has, not a list of its own.
func TestSDKQueryHistoryAnswersTheDriver(t *testing.T) {
	res, err := newClient(t, oneQuery{}).QueryHistory.List(context.Background(), sql.ListQueryHistoryRequest{})
	if err != nil {
		t.Fatalf("QueryHistory.List: %v", err)
	}

	if len(res.Res) != 1 {
		t.Fatalf("got %d queries, want 1", len(res.Res))
	}

	got := res.Res[0]
	if got.QueryId != "q-1" || got.WarehouseId != "wh-1" || got.QueryText != "SELECT 1" || got.Status != sql.QueryStatusFinished {
		t.Errorf("query = %+v", got)
	}
}
