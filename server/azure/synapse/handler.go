// Package synapse serves the Azure Synapse Analytics ARM control-plane API
// (Microsoft.Synapse/workspaces and their sqlPools, bigDataPools,
// integrationRuntimes, firewallRules and managedIdentitySqlControlSettings). Real azure-sdk-for-go armsynapse clients drive this
// surface the same way they hit management.azure.com.
//
// Workspaces own their child pools and runtimes; deleting a workspace cascades
// to all of them. The SDK's workspace create/update/delete, SQL-pool
// create/delete/pause/resume, Spark-pool create/delete and integration-runtime
// create/delete/start/stop are Begin* pollers. This handler answers them
// synchronously: a create returns 201/200 with provisioningState already
// "Succeeded" and no Azure-AsyncOperation/Location header, a delete returns
// 200/204, and an action returns 200. So the poller terminates on its first
// poll and never hangs. This mirrors the Event Hubs and Container Apps
// control-plane handlers.
//
// Synapse has no ARM-reachable data plane here: SQL/Spark query execution is out
// of scope.
package synapse

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const (
	providerName    = "Microsoft.Synapse"
	typeWorkspaces  = "workspaces"
	typeOperations  = "operations"
	operationsPath  = "providers/" + providerName + "/operations"
	childSQLPools   = "sqlPools"
	childBigData    = "bigDataPools"
	childIntRuntime = "integrationRuntimes"
	childSQLControl = "managedIdentitySqlControlSettings"
	childFirewall   = "firewallRules"

	actionPause  = "pause"
	actionResume = "resume"
	actionStart  = "start"
	actionStop   = "stop"

	actionReplaceAllFirewallRules = "replaceAllIpFirewallRules" // on the workspace

	wsActionDepth       = 2 // workspaces/{w}/{action}
	childMaxDepth       = 3 // workspaces/{w}/{child}/{name}
	childActionDepth    = 4 // ... /{name}/{action}
	sqlPoolSettingDepth = 5 // workspaces/{w}/sqlPools/{p}/{setting}/{settingName}
)

// Handler serves ARM Synapse requests.
type Handler struct {
	synapse driver.Synapse
}

// New returns a Synapse control-plane handler backed by synapse.
func New(synapse driver.Synapse) *Handler {
	return &Handler{synapse: synapse}
}

// claims reports whether r targets a Microsoft.Synapse/workspaces URL.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)

	return ok && strings.EqualFold(rp.Provider, providerName) &&
		strings.EqualFold(rp.ResourceType, typeWorkspaces)
}

func (*Handler) ownsOperations(r *http.Request) bool {
	return isOperationsPath(r.URL.Path)
}

func (*Handler) ownsNonGetOperations(r *http.Request) bool {
	return isOperationsPath(r.URL.Path) && r.Method != http.MethodGet
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	routes := server.ARMRoutes(providerName, h.claims, typeWorkspaces)
	routes = append(routes,
		server.Route{
			Service:    providerName,
			Match:      server.Match{ARM: &server.ARMType{Namespace: providerName, Type: typeOperations}},
			Owns:       h.ownsNonGetOperations,
			Codec:      azurearm.ARM,
			APIVersion: server.APIVersionDated,
		},
		server.Route{
			Service:    providerName,
			Match:      server.Match{Template: "/{providers}/{namespace}/{operations}", Methods: []string{http.MethodGet}},
			Owns:       h.ownsOperations,
			Codec:      azurearm.ARM,
			APIVersion: server.APIVersionDatedOptional,
		},
	)

	return routes
}

func isOperationsPath(urlPath string) bool {
	return strings.EqualFold(strings.Trim(urlPath, "/"), operationsPath)
}

// ServeHTTP routes a request by the parsed ARM path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isOperationsPath(r.URL.Path) {
		h.serveOperations(w, r)

		return
	}

	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	switch {
	case rp.ResourceName == "":
		h.listWorkspaces(w, r, &rp)
	case rp.SubResource == "":
		h.serveWorkspace(w, r, &rp)
	default:
		h.serveChild(w, r, &rp)
	}
}

// serveChild dispatches the child-resource routes under a workspace.
func (h *Handler) serveChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// {child}/{name}/{action} is the deepest workspace route, except for the
	// settings of a SQL pool.
	maxDepth := childActionDepth
	if _, ok := findSQLPoolSetting(rp); ok {
		maxDepth = sqlPoolSettingDepth
	}

	if azurearm.TooDeep(w, r, rp, maxDepth) {
		return
	}

	switch {
	case strings.EqualFold(rp.SubResource, childSQLPools):
		h.serveSQLPool(w, r, rp)
	case strings.EqualFold(rp.SubResource, childBigData):
		h.serveBigDataPool(w, r, rp)
	case strings.EqualFold(rp.SubResource, childIntRuntime):
		h.serveIntRuntime(w, r, rp)
	case strings.EqualFold(rp.SubResource, childSQLControl):
		h.serveSQLControl(w, r, rp)
	case strings.EqualFold(rp.SubResource, childFirewall):
		h.serveFirewallRule(w, r, rp)
	case strings.EqualFold(rp.SubResource, actionReplaceAllFirewallRules):
		h.replaceAllFirewallRules(w, r, rp)
	default:
		azurearm.WriteUnknownType(w, r, rp)
	}
}

// workspaceRef names the workspace of an ARM path.
func workspaceRef(rp *azurearm.ResourcePath) driver.WorkspaceRef {
	return driver.WorkspaceRef{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Name: rp.ResourceName}
}

// writeErr answers a driver error. ARM names a missing workspace of a child
// apart from a missing child.
func writeErr(w http.ResponseWriter, err error) {
	if cerrors.ReasonOf(err) == driver.ReasonParentNotFound {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeDeleted answers a delete: 200 when the resource existed, 204 when it
// was already absent. The Begin* delete pollers accept both.
func writeDeleted(w http.ResponseWriter, existed bool, err error) {
	switch {
	case err != nil:
		writeErr(w, err)
	case existed:
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// serveChildItem serves PUT, PATCH, GET and DELETE of one named child of a
// workspace.
func serveChildItem[T, R any](
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	put func(http.ResponseWriter, *http.Request, *azurearm.ResourcePath),
	get func(context.Context, driver.WorkspaceRef, string) (*T, error),
	del func(context.Context, driver.WorkspaceRef, string) (bool, error),
	toWire func(*T) R,
) {
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		put(w, r, rp)
	case http.MethodGet:
		v, err := get(r.Context(), workspaceRef(rp), rp.SubResourceName)
		writeResource(w, http.StatusOK, v, err, toWire)
	case http.MethodDelete:
		existed, err := del(r.Context(), workspaceRef(rp), rp.SubResourceName)
		writeDeleted(w, existed, err)
	default:
		methodNotAllowed(w)
	}
}

// writeResource answers with the wire form of one resource, or with err.
func writeResource[T, R any](w http.ResponseWriter, status int, v *T, err error, toWire func(*T) R) {
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, status, toWire(v))
}

// writeList answers with the {value:[...]} form of a list, or with err.
func writeList[T, R any](w http.ResponseWriter, list []T, err error, toWire func(*T) R) {
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listEnvelope{Value: make([]any, 0, len(list))}
	for i := range list {
		out.Value = append(out.Value, toWire(&list[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// onlyGet reports whether r is a GET, and answers 405 when it is not.
func onlyGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet {
		return true
	}

	methodNotAllowed(w)

	return false
}

func methodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}
