package azure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureprov "github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestDataPlaneKinds(t *testing.T) {
	const workspaceID = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Databricks/workspaces/ws1"

	tests := []struct {
		name, kind, host, header, want string
	}{
		{"openai host", scope.DataPlaneCognitive, "MyAcct.openai.azure.com:443", "", "MyAcct"},
		{"cognitive services host in US Gov", scope.DataPlaneCognitive, "acct.cognitiveservices.azure.us", "", "acct"},
		{"ai services host", scope.DataPlaneCognitive, "acct.services.ai.azure.com", "", "acct"},
		{"online endpoint regional host", scope.DataPlaneCognitive, "score1.eastus.inference.ml.azure.com", "", "score1"},
		{"cognitive default", scope.DataPlaneCognitive, "127.0.0.1:4568", "", ""},
		{"cosmos host", scope.DataPlaneCosmos, "Acct.documents.azure.com:443", "", "acct"},
		{"cosmos regional host", scope.DataPlaneCosmos, "acct-eastus.documents.azure.cn", "", "acct-eastus"},
		{"cosmos default", scope.DataPlaneCosmos, "127.0.0.1:4568", "", ""},
		{"databricks host", scope.DataPlaneDatabricks, "adb-123.4.azuredatabricks.net", "", "adb-123.4.azuredatabricks.net"},
		{"databricks host with port", scope.DataPlaneDatabricks, "ADB-123.4.azuredatabricks.net:443", "", "adb-123.4.azuredatabricks.net"},
		{"databricks header", scope.DataPlaneDatabricks, "127.0.0.1:4568", workspaceID, workspaceID},
		{"databricks default", scope.DataPlaneDatabricks, "127.0.0.1:4568", "", ""},
		{"event grid host", scope.DataPlaneEventGrid, "Orders.eastus-1.eventgrid.azure.net:443", "", "Orders"},
		{"event grid host in US Gov", scope.DataPlaneEventGrid, "orders.usgovvirginia-1.eventgrid.azure.us", "", "orders"},
		{"event grid default", scope.DataPlaneEventGrid, "127.0.0.1:4568", "", ""},
		{"key vault host", scope.DataPlaneKeyVault, "MyVault.vault.azure.net:443", "", "MyVault"},
		{"key vault host in China", scope.DataPlaneKeyVault, "kv1.vault.azure.cn", "", "kv1"},
		{"managed hsm host", scope.DataPlaneKeyVault, "hsm1.managedhsm.usgovcloudapi.net", "", "hsm1"},
		{"key vault default", scope.DataPlaneKeyVault, "127.0.0.1:4568", "", ""},
		{"kusto regional host", scope.DataPlaneKusto, "help.westeurope.kusto.windows.net", "", "help.westeurope"},
		{"kusto ingestion host", scope.DataPlaneKusto, "ingest-Help.westeurope.kusto.windows.net:443", "", "help.westeurope"},
		{"kusto host without a region", scope.DataPlaneKusto, "cluster1.kusto.windows.net:443", "", "cluster1"},
		{"kusto ingestion host without a cluster", scope.DataPlaneKusto, "ingest-.kusto.windows.net", "", ""},
		{"kusto default", scope.DataPlaneKusto, "localhost:4568", "", ""},
		{"kusto without a host", scope.DataPlaneKusto, "", "", ""},
		{"notification hubs host", scope.DataPlaneNotificationHubs, "My-NS.servicebus.windows.net:443", "", "My-NS"},
		{"notification hubs default", scope.DataPlaneNotificationHubs, "127.0.0.1:4568", "", ""},
		{"search host", scope.DataPlaneSearch, "svc1.search.windows.net:443", "", "svc1"},
		{"search host in US Gov", scope.DataPlaneSearch, "svc1.search.azure.us", "", "svc1"},
		{"search default", scope.DataPlaneSearch, "127.0.0.1:4568", "", ""},
		{"service bus host", scope.DataPlaneServiceBus, "MyNS.servicebus.windows.net:443", "", "myns"},
		{"service bus default", scope.DataPlaneServiceBus, "127.0.0.1:4568", "", ""},
		{"storage blob host", scope.DataPlaneStorage, "Acct.blob.core.windows.net", "", "acct"},
		{"storage host in China", scope.DataPlaneStorage, "acct.queue.core.chinacloudapi.cn", "", "acct"},
		{"storage host of no service", scope.DataPlaneStorage, "acct.other.core.windows.net", "", ""},
		{"storage default", scope.DataPlaneStorage, "127.0.0.1:4568", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k := dataPlaneKinds()[tc.kind]

			want := scope.DataPlaneParent{Service: tc.kind, Key: tc.want, Default: tc.want == ""}
			if got := k.Parent(tc.host, tc.header); got != want {
				t.Fatalf("Parent(%q) = %+v, want %+v", tc.host, got, want)
			}
		})
	}
}

// fakeDataPlane declares one route of the fake kind and one without a kind, and
// keeps the parent of the last request it served.
type fakeDataPlane struct{ got scope.DataPlaneParent }

func (*fakeDataPlane) Routes() []server.Route {
	return server.WithCodec(fakeCodec{}, []server.Route{
		{Service: "fake", DataPlane: "fake", Match: server.Match{Template: "/items"}},
		{Service: "fake", Match: server.Match{Template: "/other"}},
	})
}

type fakeCodec struct{ server.Codec }

func (fakeCodec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, "fake codec: "+cerrors.Message(err), http.StatusNotFound)
}

func (h *fakeDataPlane) ServeHTTP(_ http.ResponseWriter, r *http.Request) {
	req, _ := scope.FromContext(r.Context())
	h.got = req.DataPlane
}

func fakeScope() dataPlaneScope {
	return dataPlaneScope{
		kinds: map[string]scope.DataPlaneKind{"fake": {
			Service: "fake", HostSuffix: []string{".fake.net"}, Header: "X-Fake-Parent", Parse: databricksWorkspace,
		}},
		members: map[string]dataPlaneMember{"fake": func(_ context.Context, key string) (string, error) {
			ids := map[string]string{"": "default-id", "one.fake.net": "id-1", "two": "id-2"}
			if id, ok := ids[key]; ok {
				return id, nil
			}

			return "", cerrors.Newf(cerrors.NotFound, "no parent %s", key)
		}},
	}
}

func TestDataPlaneGate(t *testing.T) {
	tests := []struct {
		name, host, header, path, body string
		status                         int
		want                           scope.DataPlaneParent
	}{
		{
			name: "host", host: "one.fake.net:4568", path: "/items", status: http.StatusOK,
			want: scope.DataPlaneParent{Service: "fake", Key: "one.fake.net", ID: "id-1"},
		},
		{
			name: "header", host: "127.0.0.1", header: "two", path: "/items", status: http.StatusOK,
			want: scope.DataPlaneParent{Service: "fake", Key: "two", ID: "id-2"},
		},
		{
			name: "default", host: "127.0.0.1", path: "/items", status: http.StatusOK,
			want: scope.DataPlaneParent{Service: "fake", Default: true, ID: "default-id"},
		},
		{
			name: "unknown host", host: "none.fake.net", path: "/items", status: http.StatusNotFound,
			body: "fake codec: no parent none.fake.net\n",
		},
		{
			name: "unknown header", host: "127.0.0.1", header: "three", path: "/items", status: http.StatusNotFound,
			body: "fake codec: no parent three\n",
		},
		{name: "route without a kind", host: "none.fake.net", path: "/other", status: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &fakeDataPlane{}
			g := servetest.OpenGates(cloudName)
			g.Scope = newScopeResolver(fakeScope())
			srv := server.MustNew(g, h)

			r := httptest.NewRequest(http.MethodGet, tc.path, http.NoBody)
			r.Host = tc.host
			r.Header.Set("X-Fake-Parent", tc.header)

			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)

			if w.Code != tc.status || w.Body.String() != tc.body {
				t.Fatalf("answer %d %q, want %d %q", w.Code, w.Body.String(), tc.status, tc.body)
			}

			if h.got != tc.want {
				t.Fatalf("handler got parent %+v, want %+v", h.got, tc.want)
			}
		})
	}
}

// TestDataPlaneKindWithoutMember keeps the key of a kind whose provider does
// not resolve it yet.
func TestDataPlaneKindWithoutMember(t *testing.T) {
	s := fakeScope()
	s.members = nil

	want := scope.DataPlaneParent{Service: "fake", Key: "none"}

	got, err := s.resolve(context.Background(), want)
	if err != nil || got != want {
		t.Fatalf("resolve = %+v, %v, want the parent unchanged", got, err)
	}
}

// TestDataPlaneRoutesNameAKind fails for a route whose DataPlane is misspelled:
// its requests would lose their parent.
func TestDataPlaneRoutesNameAKind(t *testing.T) {
	d := DriversFrom(azureprov.New())
	kinds := dataPlaneKinds()
	used := map[string]bool{}

	hs, _ := handlers(d)
	for _, h := range hs {
		for _, route := range h.Routes() {
			if route.DataPlane == "" {
				continue
			}

			used[route.DataPlane] = true

			if _, ok := kinds[route.DataPlane]; !ok {
				t.Errorf("%T: route %+v declares the unknown data-plane kind %q", h, route.Match, route.DataPlane)
			}
		}
	}

	for name := range kinds {
		if !used[name] {
			t.Errorf("no route declares the data-plane kind %q", name)
		}
	}
}
