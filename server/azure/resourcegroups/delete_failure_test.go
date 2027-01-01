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
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azrg "github.com/stackshy/cloudemu/v2/providers/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server"
	operationssrv "github.com/stackshy/cloudemu/v2/server/azure/operations"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// groupServer is the resource group handler served next to the operations
// handler, which answers its polls.
type groupServer struct {
	*resourcegroups.Handler
	srv      http.Handler
	groups   *azrg.Mock
	registry *containers.Registry
}

func (s *groupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.srv.ServeHTTP(w, r) }

func serveGroups(t *testing.T, members ...scope.Member) *groupServer {
	t.Helper()

	o := config.NewOptions()
	records := operations.New(o.Clock, operations.Limits{Total: 100})
	groups := azrg.New(o)
	registry := containers.NewRegistry(containers.Cascade)

	for _, m := range members {
		registry.Register(m)
	}

	groups.SetMembers(registry)

	store := azrg.NewAPI(groups, intercept.New(o, "azure", intercept.WithOperations(records)), "resourcegroups")
	h := resourcegroups.NewWithStore(store, nil)

	srv, err := server.New(servetest.OpenGates("azure"), operationssrv.New(records, nil), h)
	if err != nil {
		t.Fatal(err)
	}

	return &groupServer{Handler: h, srv: srv, groups: groups, registry: registry}
}

func send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// A member that fails must not be invisible: the delete poll reports
// ResourceGroupDeletionBlocked, the group is rolled back, and the members after
// the failing one still run.
func TestResourceGroupDeleteReportsPurgeFailure(t *testing.T) {
	var log []string

	h := serveGroups(t,
		&stubMember{name: "failing", err: errors.New("storage account 'a' is locked"), log: &log},
		&stubMember{name: "later", log: &log})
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

	if len(log) != 2 {
		t.Errorf("members run = %v, want both", log)
	}

	if got := send(h, http.MethodGet, group, ""); got.Code != http.StatusOK {
		t.Errorf("group after a blocked delete = %d, want 200 (rolled back)", got.Code)
	}
}

func TestResourceGroupDeletePollSucceeds(t *testing.T) {
	h := serveGroups(t, &stubMember{name: "ok", log: new([]string)})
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
