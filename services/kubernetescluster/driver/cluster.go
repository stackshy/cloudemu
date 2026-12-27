// Package driver holds what the Kubernetes data plane and the wire server say
// about a cluster.
package driver

// Distribution picks which managed-Kubernetes build a cluster's /version looks
// like. Each cloud stamps its own suffix on gitVersion and some mark the minor
// with a "+".
type Distribution string

// Supported distributions.
const (
	DistributionUpstream Distribution = "upstream"
	DistributionEKS      Distribution = "eks"
	DistributionAKS      Distribution = "aks"
	DistributionGKE      Distribution = "gke"
)

// Flavor selects which API surface a cluster serves. A Kubernetes-flavored
// cluster serves only the upstream groups (what EKS/AKS/GKE emulate); an
// OpenShift-flavored cluster additionally serves the *.openshift.io groups and
// boots with the cluster-identity singletons (ClusterVersion, Infrastructure)
// that `oc` and the OpenShift SDKs read first.
//
// OpenShift is a strict superset of Kubernetes, so an OpenShift cluster is a
// Kubernetes cluster plus the extra groups: the flavor only ever ADDS surface.
type Flavor int

const (
	// FlavorKubernetes is a vanilla upstream cluster (the default; what
	// RegisterCluster and the EKS/AKS/GKE control planes create).
	FlavorKubernetes Flavor = iota
	// FlavorOpenShift additionally serves the *.openshift.io groups and seeds
	// the OpenShift cluster-identity singletons. Created via
	// RegisterClusterWithFlavor and the ROSA/ARO control planes.
	FlavorOpenShift
)

// ClusterCredentials is what the authenticate stage knows about a cluster: the
// managed control plane that created it, the cluster's name there, the
// Kubernetes minor version it runs and the API surface it serves.
type ClusterCredentials struct {
	Distribution Distribution
	Name         string
	Minor        int
	Flavor       Flavor
	SignIn       SignIn
}

// SignIn says how the users of an AKS cluster sign in.
type SignIn struct {
	// Entra is set for a cluster that takes Microsoft Entra tokens.
	Entra bool `json:"entra,omitempty"`
	// NoLocalAccounts is set for one that refuses the token of its
	// kubeconfigs.
	NoLocalAccounts bool `json:"noLocalAccounts,omitempty"`
}
