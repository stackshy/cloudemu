// Package postgresflex implements the Azure Database for PostgreSQL Flexible
// Server (Microsoft.DBforPostgreSQL/flexibleServers) ARM REST API as a
// server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers
// clients configured with a custom endpoint hit this handler the same way
// they hit management.azure.com.
//
// MVP coverage:
//
//	PUT    .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}            : Create
//	GET    .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}            : Get
//	PATCH  .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}            : Update
//	DELETE .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}            : Delete
//	GET    .../providers/Microsoft.DBforPostgreSQL/flexibleServers                   : List by RG
//	POST   .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}/start      : Start
//	POST   .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}/stop       : Stop
//	POST   .../providers/Microsoft.DBforPostgreSQL/flexibleServers/{name}/restart    : Restart
//
// Mutating ops return 202 Accepted with an Azure-AsyncOperation header (see
// writeAccepted); the status endpoint reports Succeeded on the first poll.
package postgresflex

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	providerName            = "Microsoft.DBforPostgreSQL"
	resourceFlexibleServers = "flexibleServers"

	subResourceStart   = "start"
	subResourceStop    = "stop"
	subResourceRestart = "restart"

	subDatabases      = "databases"
	subFirewallRules  = "firewallRules"
	subConfigurations = "configurations"
	subAdministrators = "administrators"
	// The path segment ignores case: the REST reference spells it
	// virtualendpoints, resource ids virtualEndpoints.
	subVirtualEndpoints = "virtualEndpoints"

	// childMaxDepth is the deepest child route: flexibleServers/{s}/{child}/{name}.
	childMaxDepth = 3
)

// Handler serves Microsoft.DBforPostgreSQL ARM requests against a
// relationaldb driver.
type Handler struct {
	db                 rdsdriver.RelationalDB
	nameCheckForwarded bool
}

// New returns a Postgres Flex handler backed by db.
func New(db rdsdriver.RelationalDB, opts ...Option) *Handler {
	h := &Handler{db: db}
	for _, opt := range opts {
		opt(h)
	}

	return h
}

// Option changes which routes a Handler declares.
type Option func(*Handler)

// NameCheckForwarded leaves the checkNameAvailability route of the namespace to
// Cosmos DB for PostgreSQL, which forwards flexible server names here.
func NameCheckForwarded() Option {
	return func(h *Handler) { h.nameCheckForwarded = true }
}

// claims returns true for ARM Microsoft.DBforPostgreSQL/flexibleServers paths.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName && (rp.ResourceType == resourceFlexibleServers || isNameCheck(&rp))
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	types := []string{resourceFlexibleServers, resourceTypeLocations}
	if !h.nameCheckForwarded {
		types = append(types, resourceCheckName)
	}

	return server.ARMRoutes(providerName, h.claims, types...)
}

// ServeHTTP routes the request based on path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	if isNameCheck(&rp) {
		h.serveCheckName(w, r)
		return
	}

	// Child resources and lifecycle actions live under a server name.
	if rp.SubResource != "" {
		h.serveChild(w, r, &rp)
		return
	}

	// Server-scoped or list.
	if rp.ResourceName == "" {
		h.serveServerCollection(w, r, &rp)
		return
	}

	h.serveServer(w, r, &rp)
}

// serveChild dispatches .../flexibleServers/{s}/{type}[/{name}].
func (h *Handler) serveChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	switch rp.SubResource {
	case subDatabases:
		h.serveDatabase(w, r, rp)
	case subFirewallRules:
		h.serveFirewallRule(w, r, rp)
	case subConfigurations:
		h.serveConfiguration(w, r, rp)
	case subAdministrators:
		h.serveAdministrator(w, r, rp)
	case subResourceStart, subResourceStop, subResourceRestart:
		h.serveLifecycleAction(w, r, rp)
	default:
		if strings.EqualFold(rp.SubResource, subVirtualEndpoints) {
			h.serveVirtualEndpoint(w, r, rp)
			return
		}

		azurearm.WriteUnknownType(w, r, rp)
	}
}

func (h *Handler) serveServer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateServer(w, r, rp)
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

func (h *Handler) serveServerCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listServers(w, r, rp)
}

func (h *Handler) serveLifecycleAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch rp.SubResource {
	case subResourceStart:
		h.startServer(w, r, rp)
	case subResourceStop:
		h.stopServer(w, r, rp)
	case subResourceRestart:
		h.restartServer(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "unsupported action: "+rp.SubResource))
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}

// writeAccepted answers a mutating Flexible Server call the way real ARM does:
// 202 Accepted with an Azure-AsyncOperation header. The current
// Microsoft.DBforPostgreSQL API (2025-08-01, the version azurerm pins) lists
// 202 as the only success code for PUT, PATCH, DELETE and the start, stop and
// restart actions on servers and their databases, firewall rules and
// configurations, so a 200 or 201 is rejected by go-azure-sdk. The SDK poller
// then reads the resource with a GET. body is optional.
func writeAccepted(w http.ResponseWriter, r *http.Request, body any) {
	azurearm.AcceptAsync(w, r)

	if body == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	azurearm.WriteJSON(w, http.StatusAccepted, body)
}
