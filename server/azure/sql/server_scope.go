package sql

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	resourceCheckName = "checkNameAvailability"
	serverNameType    = providerName + "/" + resourceServers
)

func requestScope(rp *azurearm.ResourcePath) scope.Scope {
	return scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}
}

// visible reports whether a resource of owner is reachable under rp. An owner
// that was never recorded (portable API, older snapshot) is reachable from
// every group.
func visible(owner scope.Scope, rp *azurearm.ResourcePath) bool {
	if owner.IsZero() {
		return true
	}

	if rp.ResourceGroup == "" {
		return strings.EqualFold(owner.Subscription, rp.Subscription)
	}

	return owner.InResourceGroup(rp.Subscription, rp.ResourceGroup)
}

// ownPath returns rp naming the item itself, for a list entry: a list path has
// no resource name, and on a subscription list no resource group.
func ownPath(rp *azurearm.ResourcePath, owner scope.Scope, name string) *azurearm.ResourcePath {
	own := *rp
	own.ResourceName = name

	if owner.ResourceGroup != "" {
		own.ResourceGroup = owner.ResourceGroup
	}

	return &own
}

// findServer returns the server rp names, or a NotFound error when there is
// none in the request's resource group.
func (h *Handler) findServer(r *http.Request, rp *azurearm.ResourcePath) (*rdsdriver.Cluster, error) {
	clusters, err := h.db.DescribeClusters(r.Context(), []string{rp.ResourceName})
	if err != nil {
		return nil, err
	}

	if len(clusters) == 0 || !visible(clusters[0].Scope, rp) {
		return nil, cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", rp.ResourceName)
	}

	return &clusters[0], nil
}

// writeErr writes err with the ARM code it names, or with the default code of
// its canonical error. Azure answers a taken name with 400.
func writeErr(w http.ResponseWriter, err error) {
	var ae *rdsdriver.AzureServerError
	if errors.As(err, &ae) {
		azurearm.WriteError(w, http.StatusBadRequest, ae.Code, cerrors.Message(err))
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeDeleted answers a DELETE: 200, or 204 when there was nothing to delete.
func writeDeleted(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case cerrors.IsNotFound(err):
		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, err)
	}
}

type nameCheckRequest struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type nameCheckResponse struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
}

// serveCheckName answers POST /subscriptions/{s}/providers/Microsoft.Sql/
// checkNameAvailability.
func (h *Handler) serveCheckName(w http.ResponseWriter, r *http.Request) {
	checker, ok := h.db.(rdsdriver.ServerNameChecker)
	if !ok {
		writeUnsupported(w, resourceCheckName)
		return
	}

	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body nameCheckRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if !strings.EqualFold(body.Type, serverNameType) {
		azurearm.WriteError(w, http.StatusBadRequest, "UnknownNameType",
			"An unknown name type was encountered during a name availability check.")

		return
	}

	res, err := checker.CheckServerName(r.Context(), body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, nameCheckResponse(*res))
}
