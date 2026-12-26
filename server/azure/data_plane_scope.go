package azure

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	eventgridsrv "github.com/stackshy/cloudemu/v2/server/azure/eventgrid"
	keyvaultsrv "github.com/stackshy/cloudemu/v2/server/azure/keyvault"
	kustosrv "github.com/stackshy/cloudemu/v2/server/azure/kusto"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	databricksHostSuffix = ".azuredatabricks.net"
	// databricksHeader carries the ARM id of the workspace a caller means.
	databricksHeader = "X-Databricks-Azure-Workspace-Resource-Id"

	kustoHostSuffix = ".kusto.windows.net"
	// kustoIngestPrefix is what the ingestion host of a cluster adds to its name.
	kustoIngestPrefix = "ingest-"

	serviceBusHostSuffix = ".servicebus.windows.net"
)

// dataPlaneKinds returns every kind a route may declare, by service.
func dataPlaneKinds() map[string]scope.DataPlaneKind {
	kinds := map[string]scope.DataPlaneKind{}

	for _, k := range []scope.DataPlaneKind{
		{Service: scope.DataPlaneCognitive, HostSuffix: cognitiveHostSuffixes(), KeepCase: true, Parse: hostLabel},
		{
			Service: scope.DataPlaneCosmos, Parse: hostLabel,
			HostSuffix: []string{".documents.azure.com", ".documents.azure.cn", ".documents.azure.us"},
		},
		{
			Service: scope.DataPlaneDatabricks, HostSuffix: []string{databricksHostSuffix}, Header: databricksHeader,
			Parse: databricksWorkspace,
		},
		{Service: scope.DataPlaneEventGrid, HostSuffix: eventgridsrv.HostSuffixes(), KeepCase: true, Parse: hostLabel},
		{Service: scope.DataPlaneKeyVault, HostSuffix: keyvaultsrv.HostSuffixes(), KeepCase: true, Parse: hostLabel},
		{Service: scope.DataPlaneKusto, HostSuffix: []string{kustoHostSuffix}, Parse: kustoCluster},
		{
			Service: scope.DataPlaneNotificationHubs, HostSuffix: []string{serviceBusHostSuffix},
			KeepCase: true, Parse: hostLabel,
		},
		{
			Service: scope.DataPlaneSearch, KeepCase: true, Parse: hostLabel,
			HostSuffix: []string{".search.windows.net", ".search.azure.cn", ".search.azure.us"},
		},
		{Service: scope.DataPlaneServiceBus, HostSuffix: []string{serviceBusHostSuffix}, Parse: hostLabel},
		{Service: scope.DataPlaneStorage, HostSuffix: azurearm.StorageHostSuffixes(), Parse: storageAccount},
	} {
		kinds[k.Service] = k
	}

	return kinds
}

// cognitiveHostSuffixes are the endpoints of an Azure AI account, and of the
// Machine Learning online endpoints the same handler scores.
func cognitiveHostSuffixes() []string {
	return []string{
		".openai.azure.com", ".openai.azure.cn", ".openai.azure.us",
		".cognitiveservices.azure.com", ".cognitiveservices.azure.cn", ".cognitiveservices.azure.us",
		".services.ai.azure.com", ".services.ai.azure.cn", ".services.ai.azure.us",
		".inference.ml.azure.com",
	}
}

// databricksWorkspace returns the workspace host, or without one the ARM id of
// the workspace from the header.
func databricksWorkspace(host, header string) (string, bool) {
	if host != "" {
		return host, true
	}

	return header, header != ""
}

// kustoCluster returns the cluster of a query or ingestion host with its
// region, because cluster names are unique per region only.
func kustoCluster(host, _ string) (string, bool) {
	name := strings.TrimPrefix(strings.TrimSuffix(host, kustoHostSuffix), kustoIngestPrefix)

	return name, name != "" && !strings.HasPrefix(name, ".")
}

// hostLabel returns the first label of the host, where most services put the
// name of the resource: {vault}.vault.azure.net.
func hostLabel(host, _ string) (string, bool) {
	name, _, _ := strings.Cut(host, ".")

	return name, name != ""
}

func storageAccount(host, _ string) (string, bool) {
	account, _, ok := azurearm.StorageHost(host)

	return account, ok
}

// dataPlaneMember is the part of a provider that knows the parents of one kind.
type dataPlaneMember struct {
	// id returns the id of the parent key names, or a NotFound error. The
	// empty key is the default parent.
	id func(ctx context.Context, key string) (string, error)
	// writeError writes an error of id the way the service does.
	writeError func(w http.ResponseWriter, err error)
}

// dataPlaneMembers returns the providers that resolve the parents of a kind.
func dataPlaneMembers(d *Drivers) map[string]dataPlaneMember {
	members := map[string]dataPlaneMember{}

	if ws, ok := d.DatabricksDataPlane.(dbxdriver.WorkspaceResolver); ok {
		members[scope.DataPlaneDatabricks] = dataPlaneMember{id: ws.ResolveWorkspace, writeError: databricks.WriteDataPlaneError}
	}

	if d.Kusto != nil {
		members[scope.DataPlaneKusto] = dataPlaneMember{id: d.Kusto.ResolveCluster, writeError: kustosrv.WriteError}
	}

	return members
}

// dataPlaneScope finds the parent resource of data-plane calls. The scope stage
// calls parent and the containers stage calls resolve.
type dataPlaneScope struct {
	kinds   map[string]scope.DataPlaneKind
	members map[string]dataPlaneMember
}

// parent returns what the request names as its parent. ok is false when the
// route declares no kind.
func (s dataPlaneScope) parent(route *server.Route, r *http.Request) (p scope.DataPlaneParent, ok bool) {
	if route == nil {
		return p, false
	}

	k, ok := s.kinds[route.DataPlane]
	if !ok {
		return p, false
	}

	return k.Parent(r.Host, r.Header.Get(k.Header)), true
}

// resolve returns p with the id its provider keeps it under. A named parent
// that does not exist is an error. A kind without a member stays as it is.
func (s dataPlaneScope) resolve(ctx context.Context, p scope.DataPlaneParent) (scope.DataPlaneParent, error) {
	m, ok := s.members[p.Service]
	if !ok {
		return p, nil
	}

	id, err := m.id(ctx, p.Key)
	if err != nil {
		return p, err
	}

	p.ID = id

	return p, nil
}

// newDataPlaneGate runs both steps before dispatch and puts the parent in the
// request context. find is the server's Resolve.
func newDataPlaneGate(s dataPlaneScope, find func(*http.Request) (*http.Request, *server.Route, server.Handler)) preDispatch {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if isControlPlane(r.URL.Path) {
			return r, true
		}

		_, route, _ := find(r)

		p, ok := s.parent(route, r)
		if !ok {
			return r, true
		}

		p, err := s.resolve(r.Context(), p)
		if err != nil {
			s.members[p.Service].writeError(w, err)

			return r, false
		}

		return r.WithContext(scope.WithDataPlane(r.Context(), p)), true
	}
}
