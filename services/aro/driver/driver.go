// Package driver holds the types of Azure Red Hat OpenShift (ARO)
// implementations: clusters, the inputs that write them and the error for a
// property that cannot change. ARO is an Azure-only service, so it has a single
// provider implementation.
package driver

import (
	"context"
	"time"
)

// ARO manages the OpenShift clusters.
//
//cloudemu:primary
type ARO interface {
	// CreateOrUpdateCluster provisions (or updates) an ARO cluster. On first
	// creation it registers an OpenShift-flavored data-plane ClusterState so the
	// cluster's kubeconfig is immediately usable; the cluster comes up Succeeded.
	CreateOrUpdateCluster(ctx context.Context, input ClusterInput) (*OpenShiftCluster, error)
	// GetCluster returns a cluster by resource group and name.
	GetCluster(ctx context.Context, subscription, rg, name string) (*OpenShiftCluster, error)
	// ListClustersByResourceGroup lists clusters in a resource group.
	ListClustersByResourceGroup(ctx context.Context, subscription, rg string) []OpenShiftCluster
	// ListClusters lists all clusters in a subscription.
	ListClusters(ctx context.Context, subscription string) []OpenShiftCluster
	// UpdateCluster applies a PATCH: tags are replaced when given. A different
	// version or API server visibility is ReasonPropertyChangeNotAllowed, as in the ARO RP
	// update policy; the stored value is accepted. An unknown cluster is NotFound.
	UpdateCluster(ctx context.Context, subscription, rg, name string, upd ClusterUpdate) (*OpenShiftCluster, error)
	// DeleteCluster removes a cluster and deregisters its data plane.
	DeleteCluster(ctx context.Context, subscription, rg, name string) error
	// Kubeconfig returns the admin kubeconfig for a cluster (the ARM
	// listAdminCredentials response). When a data plane is wired it points at the
	// per-cluster OpenShift API under /k8s/<uid>; otherwise a NOT-IMPLEMENTED
	// sentinel, mirroring AKS.
	Kubeconfig(subscription, rg, name string) []byte
	// Credentials returns the kubeadmin login of a cluster (the ARM listCredentials
	// response). It is the one the cluster's OAuth server takes until a user
	// removes the Secret kubeadmin from it.
	Credentials(ctx context.Context, subscription, rg, name string) (*Credentials, error)
}

// OpenShiftCluster is a stored ARO cluster.
type OpenShiftCluster struct {
	ID                string
	Name              string
	ResourceGroup     string
	Subscription      string
	Location          string
	ProvisioningState string
	Version           string
	ConsoleURL        string
	APIServerURL      string
	// APIServerVisibility is Public or Private, set at creation.
	APIServerVisibility string
	Tags                map[string]string
	CreatedAt           time.Time
}

// ClusterInput is the create/update payload the server handler decodes from ARM.
type ClusterInput struct {
	Subscription  string
	ResourceGroup string
	Name          string
	Location      string
	Version       string
	// APIServerVisibility is Public or Private; empty means Public on create
	// and the stored value on update.
	APIServerVisibility string
	Tags                map[string]string
}

// ClusterUpdate is the PATCH payload: a nil Tags map and an empty string leave
// that field unchanged.
type ClusterUpdate struct {
	Tags                map[string]string
	Version             string
	APIServerVisibility string
}

// Credentials are the login of the cluster administrator.
type Credentials struct {
	Username, Password string
}

// ReasonPropertyChangeNotAllowed is an InvalidArgument for a change of a property
// that ARM does not let a PUT or PATCH change.
const ReasonPropertyChangeNotAllowed = "PropertyChangeNotAllowed"
