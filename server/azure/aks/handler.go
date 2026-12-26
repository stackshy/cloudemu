// Package aks implements the Azure Kubernetes Service (Microsoft.ContainerService)
// ARM REST API as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice
// clients configured with a custom endpoint hit this handler the same way they
// hit management.azure.com.
//
// Wave 1 coverage (control plane only):
//
//	PUT    .../providers/Microsoft.ContainerService/managedClusters/{name}                                         : Create or update cluster
//	GET    .../providers/Microsoft.ContainerService/managedClusters/{name}                                         : Get cluster
//	PATCH  .../providers/Microsoft.ContainerService/managedClusters/{name}                                         : Update tags
//	DELETE .../providers/Microsoft.ContainerService/managedClusters/{name}                                         : Delete cluster (cascade)
//	GET    .../providers/Microsoft.ContainerService/managedClusters                                                : List in resource group
//	GET    /subscriptions/{s}/providers/Microsoft.ContainerService/managedClusters                                 : List in subscription
//	PUT    .../managedClusters/{name}/agentPools/{pool}                                                            : Create or update pool
//	GET    .../managedClusters/{name}/agentPools/{pool}                                                            : Get pool
//	DELETE .../managedClusters/{name}/agentPools/{pool}                                                            : Delete pool
//	GET    .../managedClusters/{name}/agentPools                                                                   : List pools
//	PUT    .../managedClusters/{name}/maintenanceConfigurations/{cfg}                                              : Upsert maintenance cfg
//	GET    .../managedClusters/{name}/maintenanceConfigurations/{cfg}                                              : Get maintenance cfg
//	DELETE .../managedClusters/{name}/maintenanceConfigurations/{cfg}                                              : Delete maintenance cfg
//	GET    .../managedClusters/{name}/maintenanceConfigurations                                                    : List maintenance cfgs
//	POST   .../managedClusters/{name}/listClusterAdminCredential                                                   : Stub kubeconfig
//	POST   .../managedClusters/{name}/listClusterUserCredential                                                    : Stub kubeconfig
//	POST   .../managedClusters/{name}/listClusterMonitoringUserCredential                                          : Stub kubeconfig
//	POST   .../managedClusters/{name}/rotateClusterCertificates                                                    : Cert rotation no-op
//	POST   .../managedClusters/{name}/start                                                                        : Start cluster
//	POST   .../managedClusters/{name}/stop                                                                         : Stop cluster
//
// The Kubernetes data plane (Deployments / Services / Pods) is intentionally
// NOT served: that lands in Wave 2. The kubeconfig blobs we return point
// at https://AKS-DATAPLANE-NOT-IMPLEMENTED.cloudemu.local so a caller that
// tries to talk Kubernetes immediately fails with a clear sentinel.
//
// Mutating ops return 200 OK with the resource body inline so the SDK's LRO
// poller terminates on the first response.
package aks

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

const providerName = "Microsoft.ContainerService"

// Backend is the minimal AKS surface the handler needs. *aks.Mock satisfies
// it; tests can swap a fake by satisfying the same methods.
type Backend interface {
	CreateOrUpdateCluster(ctx context.Context, input driver.ClusterInput) (*driver.ManagedCluster, error)
	GetCluster(ctx context.Context, rg, name string) (*driver.ManagedCluster, error)
	UpdateClusterTags(ctx context.Context, rg, name string, tags map[string]string) (*driver.ManagedCluster, error)
	DeleteCluster(ctx context.Context, rg, name string) error
	ListClustersByResourceGroup(ctx context.Context, rg string) ([]driver.ManagedCluster, error)
	ListClusters(ctx context.Context) ([]driver.ManagedCluster, error)
	RotateClusterCertificates(ctx context.Context, rg, name string) error

	StartCluster(ctx context.Context, rg, name string) (*driver.ManagedCluster, error)
	StopCluster(ctx context.Context, rg, name string) (*driver.ManagedCluster, error)

	CreateOrUpdateAgentPool(ctx context.Context, rg, cluster string, in driver.AgentPoolInput) (*driver.AgentPool, error)
	GetAgentPool(ctx context.Context, rg, cluster, pool string) (*driver.AgentPool, error)
	DeleteAgentPool(ctx context.Context, rg, cluster, pool string) error
	ListAgentPools(ctx context.Context, rg, cluster string) ([]driver.AgentPool, error)

	CreateOrUpdateMaintenanceConfig(
		ctx context.Context, rg, cluster, name string, props map[string]any,
	) (*driver.MaintenanceConfig, error)
	GetMaintenanceConfig(ctx context.Context, rg, cluster, name string) (*driver.MaintenanceConfig, error)
	DeleteMaintenanceConfig(ctx context.Context, rg, cluster, name string) error
	ListMaintenanceConfigs(ctx context.Context, rg, cluster string) ([]driver.MaintenanceConfig, error)

	Kubeconfig(rg, name string) []byte
}

// Handler serves Microsoft.ContainerService ARM requests against an AKS Backend.
type Handler struct {
	be Backend
}

// New returns an AKS handler backed by be.
func New(be Backend) *Handler {
	return &Handler{be: be}
}

// rgPurger is the optional capability *aks.Mock exposes for the
// resource-group delete cascade.
type rgPurger interface {
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// PurgeResourceGroup deletes every managed cluster, with its agent pools and
// maintenance configurations, in the resource group, backing the
// resource-group cascade delete. A backend without the capability is reported
// as an error rather than silently skipped.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	p, ok := h.be.(rgPurger)
	if !ok {
		return cerrors.Newf(cerrors.Unimplemented, "aks backend %T cannot purge a resource group", h.be)
	}

	return p.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for ARM Microsoft.ContainerService managedClusters
// paths, plus the locations/operationStatuses paths start/stop cluster poll.
// AKS uses a mix of "managedClusters" and "managedclusters" in URL templates
// across SDK operations, so the match is case-insensitive on the resource type.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	if !strings.EqualFold(rp.Provider, providerName) {
		return false
	}

	if strings.EqualFold(rp.ResourceType, resourceTypeLocations) &&
		strings.EqualFold(rp.SubResource, subOperationStatuses) {
		return true
	}

	return strings.EqualFold(rp.ResourceType, resourceTypeManagedClusters)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceTypeManagedClusters, resourceTypeLocations+"/"+subOperationStatuses)
}

// ServeHTTP routes the request based on path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	// LRO status poll for start/stop: .../locations/{loc}/operationStatuses/{id}.
	if strings.EqualFold(rp.ResourceType, resourceTypeLocations) {
		h.operationStatus(w, r)
		return
	}

	// Subscription-scoped or RG-scoped collection: no resourceName.
	if rp.ResourceName == "" {
		h.serveClusterCollection(w, r, &rp)
		return
	}

	h.serveClusterSubResource(w, r, &rp)
}

// serveClusterSubResource routes every named-cluster path: the cluster
// resource itself (empty sub-resource) and each of its POST actions / nested
// collections.
func (h *Handler) serveClusterSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch {
	case strings.EqualFold(rp.SubResource, "agentPools"):
		h.serveAgentPoolRoute(w, r, rp)
	case strings.EqualFold(rp.SubResource, "maintenanceConfigurations"):
		h.serveMaintenanceRoute(w, r, rp)
	case strings.EqualFold(rp.SubResource, "listClusterAdminCredential"),
		strings.EqualFold(rp.SubResource, "listClusterUserCredential"),
		strings.EqualFold(rp.SubResource, "listClusterMonitoringUserCredential"):
		h.serveListCredentials(w, r, rp)
	case strings.EqualFold(rp.SubResource, "rotateClusterCertificates"):
		h.serveRotateCertificates(w, r, rp)
	case strings.EqualFold(rp.SubResource, clusterActionStart):
		postClusterAction(w, r, rp, h.be.StartCluster)
	case strings.EqualFold(rp.SubResource, clusterActionStop):
		postClusterAction(w, r, rp, h.be.StopCluster)
	case rp.SubResource == "":
		h.serveCluster(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented",
			"AKS sub-resource not implemented: "+rp.SubResource)
	}
}

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateCluster(w, r, rp)
	case http.MethodGet:
		h.getCluster(w, r, rp)
	case http.MethodPatch:
		h.updateClusterTags(w, r, rp)
	case http.MethodDelete:
		h.deleteCluster(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveClusterCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listClusters(w, r, rp)
}

//nolint:dupl // sub-resource route shapes are intentionally typed; sharing via generics adds noise.
func (h *Handler) serveAgentPoolRoute(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listAgentPools(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateAgentPool(w, r, rp)
	case http.MethodGet:
		h.getAgentPool(w, r, rp)
	case http.MethodDelete:
		h.deleteAgentPool(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

//nolint:dupl // sub-resource route shapes are intentionally typed; sharing via generics adds noise.
func (h *Handler) serveMaintenanceRoute(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listMaintenanceConfigs(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateMaintenanceConfig(w, r, rp)
	case http.MethodGet:
		h.getMaintenanceConfig(w, r, rp)
	case http.MethodDelete:
		h.deleteMaintenanceConfig(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveListCredentials(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	h.listClusterCredentials(w, r, rp)
}

func (h *Handler) serveRotateCertificates(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	h.rotateClusterCertificates(w, r, rp)
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}
