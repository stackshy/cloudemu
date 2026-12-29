package azure

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
)

var updateRoutingGolden = flag.Bool("update", false, "rewrite testdata/routing_golden.txt rows without an expected-after value")

// goldenSub is the default subscription of the library provider.
const goldenSub = "/subscriptions/00000000-0000-0000-0000-000000000000"

// goldenAssemble builds the Azure server the way serve does, with the shared
// Kubernetes data plane, and returns its dispatcher, the handler New returns
// with the dispatcher inside it, and the handlers New lists for the same
// drivers.
func goldenAssemble(t *testing.T) (*server.Server, http.Handler, []server.Handler) {
	t.Helper()

	d := DriversFrom(cloudemu.NewAzure(config.WithAzureSubscriptions(strings.TrimPrefix(goldenSub, "/subscriptions/"))))
	d.K8sAPI = kubernetes.NewAPIServer()
	h := New(d)
	hs, _ := handlers(d)

	return serverOf(t, h), h, hs
}

// TestRoutingGolden pins which handler type the Azure dispatcher picks for each
// request shape. [empty] rows run on a fresh server. [storage] rows run on a
// server where the storage account same1 and a default-namespace container,
// queue and table also named same1 exist; each records the handler and which
// one answered, read from the seeded marker in the answer (account or
// default) or its status.
func TestRoutingGolden(t *testing.T) {
	empty, _, hs := goldenAssemble(t)

	storageSrv, storage, _ := goldenAssemble(t)
	seedSameNameStorage(t, storage)

	rows := servetest.CheckRoutingGolden(t, "testdata/routing_golden.txt", *updateRoutingGolden, func(row servetest.RoutingRow) string {
		switch row.Section {
		case "empty":
			return winner(empty, row.Request())
		case "storage":
			return winner(storageSrv, row.Request()) + ":" + storageAnswer(storage, row.Request())
		}

		t.Fatalf("%s: unknown section %q", row.Name(), row.Section)

		return ""
	})

	servetest.CheckRoutingCoverage(t, rows, hs)
}

// TestRoutesLeaveBodyIntact checks that no route predicate truncates a large
// body.
func TestRoutesLeaveBodyIntact(t *testing.T) {
	_, _, hs := goldenAssemble(t)
	servetest.CheckBodyIntact(t, hs)
}

// TestRouteCodecs checks that every route names the codec of its errors.
func TestRouteCodecs(t *testing.T) {
	_, _, hs := goldenAssemble(t)
	servetest.CheckCodecs(t, hs)
}

// TestGuardARMRoutesAskForVersion checks that every ARM route asks for an api-version:
// each route with an ARM resource type, and the route of each golden row whose
// path is under an ARM root.
func TestGuardARMRoutesAskForVersion(t *testing.T) {
	srv, _, hs := goldenAssemble(t)

	for _, h := range hs {
		for _, route := range h.Routes() {
			if route.Match.ARM != nil && route.APIVersion != server.APIVersionDated {
				t.Errorf("%T: the route of %s has no APIVersion: server.APIVersionDated", h, route.Service)
			}
		}
	}

	rows, err := servetest.ReadRoutingGolden("testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	for _, row := range rows {
		r := row.Request()
		if _, route, h := srv.Resolve(r); route != nil && isARMPath(r.URL.Path) && route.APIVersion != server.APIVersionDated {
			t.Errorf("%s: %T serves an ARM path on a route without APIVersion: server.APIVersionDated", row.Name(), h)
		}
	}
}

// Marker bodies of the seeded same-name storage.
const (
	markerAccount = "account"
	markerDefault = "default"
)

// User agents that make a bare-host request a Queue or Table call.
const (
	queueAgent = "azsdk-go-azqueue/v1.0.0"
	tableAgent = "azsdk-go-aztables/v1.0.0"
)

// seedSameNameStorage creates the storage account same1 and, in the default
// namespace, a container, queue and table also named same1. Each holds an
// item whose body is "default"; the account holds container box, queue que2 and
// table tbl2 whose items say "account".
func seedSameNameStorage(t *testing.T, h http.Handler) {
	t.Helper()

	const (
		acctHost  = "same1.blob.core.windows.net"
		queueHost = "same1.queue.core.windows.net"
		tableHost = "same1.table.core.windows.net"
		entity    = `{"PartitionKey":"p","RowKey":"r","v":"%s"}`
		message   = `<QueueMessage><MessageText>%s</MessageText></QueueMessage>`
	)

	steps := []struct {
		method, host, target, body string
		header                     map[string]string
	}{
		{http.MethodPut, "", goldenSub + "/resourcegroups/rg1?api-version=2021-04-01", `{"location":"eastus"}`, nil},
		{
			http.MethodPut, "", goldenSub + "/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/same1?api-version=2023-01-01",
			`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`, nil,
		},
		{http.MethodPut, "", "/same1?restype=container", "", nil},
		{http.MethodPut, "", "/same1/box/k", markerDefault, map[string]string{"X-Ms-Blob-Type": "BlockBlob"}},
		{http.MethodPut, acctHost, "/box?restype=container", "", nil},
		{http.MethodPut, acctHost, "/box/k", markerAccount, map[string]string{"X-Ms-Blob-Type": "BlockBlob"}},
		{http.MethodPut, "", "/same1", "", map[string]string{"User-Agent": queueAgent}},
		{http.MethodPost, "", "/same1/messages", fmt.Sprintf(message, markerDefault), map[string]string{"User-Agent": queueAgent}},
		{http.MethodPut, queueHost, "/que2", "", nil},
		{http.MethodPost, queueHost, "/que2/messages", fmt.Sprintf(message, markerAccount), nil},
		{http.MethodPost, "", "/Tables", `{"TableName":"same1"}`, map[string]string{"User-Agent": tableAgent, "Content-Type": "application/json"}},
		{http.MethodPost, "", "/same1", fmt.Sprintf(entity, markerDefault), map[string]string{"User-Agent": tableAgent, "Content-Type": "application/json"}},
		{http.MethodPost, tableHost, "/Tables", `{"TableName":"tbl2"}`, map[string]string{"Content-Type": "application/json"}},
		{http.MethodPost, tableHost, "/tbl2", fmt.Sprintf(entity, markerAccount), map[string]string{"Content-Type": "application/json"}},
	}

	for _, s := range steps {
		req := httptest.NewRequest(s.method, s.target, strings.NewReader(s.body))
		if s.host != "" {
			req.Host = s.host
		}

		for k, v := range s.header {
			req.Header.Set(k, v)
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code >= http.StatusBadRequest {
			t.Fatalf("seed %s %s%s: %d %s", s.method, s.host, s.target, rec.Code, rec.Body.String())
		}
	}
}

// storageAnswer serves r and names who answered: the seeded marker in the
// body, or the status when the body holds neither.
func storageAnswer(h http.Handler, r *http.Request) string {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)

	body := rec.Body.String()

	switch {
	case strings.Contains(body, markerAccount):
		return markerAccount
	case strings.Contains(body, markerDefault):
		return markerDefault
	}

	return strconv.Itoa(rec.Code)
}

// winner is the type of the handler srv routes r to.
func winner(srv *server.Server, r *http.Request) string {
	_, _, h := srv.Resolve(r)
	if oh, ok := h.(*overlayHandler); ok {
		h = oh.Handler
	}

	return fmt.Sprintf("%T", h)
}
