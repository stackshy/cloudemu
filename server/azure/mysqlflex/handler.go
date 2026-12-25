// Package mysqlflex implements the Azure Database for MySQL: Flexible Server
// (Microsoft.DBforMySQL/flexibleServers) ARM REST API as a server.Handler.
// Real github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/mysql/armmysqlflexibleservers
// clients configured with a custom endpoint hit this handler the same way they
// hit management.azure.com.
//
// MVP coverage:
//
//	PUT    .../providers/Microsoft.DBforMySQL/flexibleServers/{name}          : Create
//	GET    .../providers/Microsoft.DBforMySQL/flexibleServers/{name}          : Get
//	PATCH  .../providers/Microsoft.DBforMySQL/flexibleServers/{name}          : Update
//	DELETE .../providers/Microsoft.DBforMySQL/flexibleServers/{name}          : Delete
//	GET    .../providers/Microsoft.DBforMySQL/flexibleServers                 : List
//	POST   .../providers/Microsoft.DBforMySQL/flexibleServers/{name}/start    : Start
//	POST   .../providers/Microsoft.DBforMySQL/flexibleServers/{name}/stop     : Stop
//	POST   .../providers/Microsoft.DBforMySQL/flexibleServers/{name}/restart  : Restart
//
// Mutating ops return 200 OK with the resource body inline so the SDK's LRO
// poller terminates on the first response.
package mysqlflex

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	providerName        = "Microsoft.DBforMySQL"
	resourceFlexServers = "flexibleServers"

	subStart    = "start"
	subStop     = "stop"
	subRestart  = "restart"
	subFailover = "failover"

	subDatabases      = "databases"
	subFirewallRules  = "firewallRules"
	subConfigurations = "configurations"
	subUpdateConfigs  = "updateConfigurations"

	// childMaxDepth is the deepest child route: flexibleServers/{s}/{child}/{name}.
	childMaxDepth = 3
)

// Handler serves Microsoft.DBforMySQL/flexibleServers ARM requests against a
// relationaldb driver.
type Handler struct {
	db rdsdriver.RelationalDB
}

// New returns a MySQL Flexible Server handler backed by db.
func New(db rdsdriver.RelationalDB) *Handler {
	return &Handler{db: db}
}

// PurgeResourceGroup deletes every flexible server in the resource group, with
// its child resources, backing the resource-group cascade.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return azurearm.PurgeVia(ctx, h.db, subscription, resourceGroup)
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for ARM Microsoft.DBforMySQL/flexibleServers paths.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName && rp.ResourceType == resourceFlexServers
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceFlexServers)
}

// ServeHTTP routes the request based on path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	// Child resources and server actions live under a server name.
	if rp.SubResource != "" {
		if azurearm.TooDeep(w, r, &rp, childMaxDepth) {
			return
		}

		switch rp.SubResource {
		case subDatabases:
			h.serveDatabase(w, r, &rp)
		case subFirewallRules:
			h.serveFirewallRule(w, r, &rp)
		case subConfigurations:
			h.serveConfiguration(w, r, &rp)
		case subUpdateConfigs:
			h.batchUpdateConfigurations(w, r, &rp)
		case subStart, subStop, subRestart, subFailover:
			h.serveAction(w, r, &rp)
		default:
			azurearm.WriteUnknownType(w, r, &rp)
		}

		return
	}

	// Server-scoped or list.
	if rp.ResourceName == "" {
		h.serveCollection(w, r, &rp)
		return
	}

	h.serveServer(w, r, &rp)
}

func (h *Handler) serveServer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createServer(w, r, rp)
	case http.MethodGet:
		h.getServer(w, r, rp)
	case http.MethodPatch:
		h.updateServer(w, r, rp)
	case http.MethodDelete:
		h.deleteServer(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listServers(w, r, rp)
}

func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch rp.SubResource {
	case subStart:
		h.startServer(w, r, rp)
	case subStop:
		h.stopServer(w, r, rp)
	case subRestart:
		h.restartServer(w, r, rp)
	case subFailover:
		h.failoverServer(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "unsupported action: "+rp.SubResource)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}
