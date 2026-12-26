package resourcegroups_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	azrg "github.com/stackshy/cloudemu/v2/providers/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server"
	operationssrv "github.com/stackshy/cloudemu/v2/server/azure/operations"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
)

type failingPurger struct{ ran *bool }

func (p failingPurger) PurgeResourceGroup(context.Context, string, string) error {
	*p.ran = true

	return errors.New("storage account 'a' is locked")
}

type countingPurger struct{ ran *bool }

func (p countingPurger) PurgeResourceGroup(context.Context, string, string) error {
	*p.ran = true

	return nil
}

// groupServer is the resource group handler served next to the operations
// handler, which answers its polls.
type groupServer struct {
	*resourcegroups.Handler
	srv http.Handler
}

func (s *groupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.srv.ServeHTTP(w, r) }

func serveGroups(t *testing.T, purgers ...resourcegroups.ResourceGroupPurger) *groupServer {
	t.Helper()

	o := config.NewOptions()
	records := operations.New(o.Clock, operations.Limits{Total: 100})
	store := azrg.NewAPI(azrg.New(o), intercept.New(o, "azure", intercept.WithOperations(records)), "resourcegroups")
	h := resourcegroups.NewWithStore(store, nil, purgers...)

	srv, err := server.New(server.Gates{Cloud: "azure"}, operationssrv.New(records, nil), h)
	if err != nil {
		t.Fatal(err)
	}

	return &groupServer{Handler: h, srv: srv}
}

func send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// A purger that fails must not be invisible: the delete poll reports
// ResourceGroupDeletionBlocked, the group is rolled back, and the purgers after
// the failing one still run.
func TestResourceGroupDeleteReportsPurgeFailure(t *testing.T) {
	var failed, later bool

	h := serveGroups(t, failingPurger{&failed}, countingPurger{&later})
	group := "/subscriptions/s1/resourcegroups/rg1"

	send(h, http.MethodPut, group, `{"location":"eastus"}`)

	del := send(h, http.MethodDelete, group, "")
	if del.Code != http.StatusAccepted {
		t.Fatalf("delete = %d, want 202", del.Code)
	}

	poll := send(h, http.MethodGet, strings.TrimPrefix(del.Header().Get("Location"), "http://example.com"), "")
	if poll.Code != http.StatusConflict || !strings.Contains(poll.Body.String(), "ResourceGroupDeletionBlocked") {
		t.Fatalf("poll = %d %s, want 409 ResourceGroupDeletionBlocked", poll.Code, poll.Body.String())
	}

	if !failed || !later {
		t.Errorf("purgers ran failing=%v later=%v, want both", failed, later)
	}

	if got := send(h, http.MethodGet, group, ""); got.Code != http.StatusOK {
		t.Errorf("group after a blocked delete = %d, want 200 (rolled back)", got.Code)
	}
}

func TestResourceGroupDeletePollSucceeds(t *testing.T) {
	var ran bool

	h := serveGroups(t, countingPurger{&ran})
	group := "/subscriptions/s1/resourcegroups/rg2"

	send(h, http.MethodPut, group, `{"location":"eastus"}`)

	del := send(h, http.MethodDelete, group, "")

	poll := send(h, http.MethodGet, strings.TrimPrefix(del.Header().Get("Location"), "http://example.com"), "")
	if poll.Code != http.StatusOK {
		t.Fatalf("poll = %d, want 200", poll.Code)
	}

	if got := send(h, http.MethodGet, group, ""); got.Code != http.StatusNotFound {
		t.Errorf("group after delete = %d, want 404", got.Code)
	}
}
