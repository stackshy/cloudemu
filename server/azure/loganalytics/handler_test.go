package loganalytics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatchlogs"
)

// TestDriverWithoutWorkspaces serves a logging driver of another cloud, which
// has no Log Analytics workspaces.
func TestDriverWithoutWorkspaces(t *testing.T) {
	h := New(cloudwatchlogs.New(config.NewOptions()))

	req := httptest.NewRequest(http.MethodGet,
		"/subscriptions/s/resourceGroups/rg/providers/Microsoft.OperationalInsights/workspaces/ws?api-version=2022-10-01", http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", rec.Code)
	}

	if err := h.PurgeResourceGroup(context.Background(), "s", "rg"); cerrors.GetCode(err) != cerrors.Unimplemented {
		t.Fatalf("purge = %v, want Unimplemented", err)
	}
}
