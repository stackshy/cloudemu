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

	d := DriversFrom(cloudemu.NewAzure())
	d.K8sAPI = kubernetes.NewAPIServer()
	h := New(d)
	hs, _ := handlers(d)

	return dispatcherOf(t, h), h, hs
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
			return fmt.Sprintf("%T", empty.Match(row.Request()))
		case "storage":
			return fmt.Sprintf("%T", storageSrv.Match(row.Request())) + ":" + storageAnswer(storage, row.Request())
		}

		t.Fatalf("%s: unknown section %q", row.Name(), row.Section)

		return ""
	})

	servetest.CheckRoutingCoverage(t, rows, hs)
}

// TestDeclaredRoutesMatchGolden resolves the golden rows with routers built
// from the routes the Azure handlers declare, over the same two states. Each
// row must reach the handler the dispatcher picks today; a [storage] row
// compares the handler only, since who answers inside it changes with the
// storage resolver, not the route, and so does an operation poll row, whose
// route is declared in WS3-21. Two kinds of rows already route as they will:
// the E1 rows reach no route, so the router answers them with Azure's
// not-implemented error, and the host rule keeps the blob catch-all off a
// Key Vault host.
func TestDeclaredRoutesMatchGolden(t *testing.T) {
	_, _, empty := goldenAssemble(t)

	_, storage, seeded := goldenAssemble(t)
	seedSameNameStorage(t, storage)

	routers := map[string]*server.Router{}

	for section, hs := range map[string][]server.Handler{"empty": empty, "storage": seeded} {
		rt, err := server.NewRouter(hs)
		if err != nil {
			t.Fatal(err)
		}

		routers[section] = rt
	}

	rows, err := servetest.ReadRoutingGolden("testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	for i := range rows {
		row := &rows[i]

		_, _, h := routers[row.Section].Resolve(row.Request())
		got := fmt.Sprintf("%T", h)
		today, _, _ := strings.Cut(row.Winner, ":")

		switch {
		case row.ExpectedAfter == "" || row.ExpectedAfter == operationsRoute || row.Section == "storage":
			if got != today {
				t.Errorf("%s: declared winner %s, want %s", row.Name(), got, today)
			}
		case row.ExpectedAfter == servetest.UnknownRoute:
			if got != servetest.NoHandler {
				t.Errorf("%s: declared winner %s, want no route", row.Name(), got)
			}
		case got == today:
			t.Errorf("%s: declared winner is still %s", row.Name(), got)
		}
	}
}

// operationsRoute is the expected-after value of an operation poll row.
const operationsRoute = "operations"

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
