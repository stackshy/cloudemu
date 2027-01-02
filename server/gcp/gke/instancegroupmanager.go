package gke

import (
	"net/http"

	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

// InstanceGroupManagerRegistrar is the compute service the GKE handler asks for
// the managed instance groups (MIGs) of node pools. The GKE provider makes,
// resizes and removes them.
//
// The Terraform google provider derives node_count by summing the targetSize of
// the MIGs a node pool's instanceGroupUrls point at (via compute
// instanceGroupManagers), so a URL must resolve to one.
type InstanceGroupManagerRegistrar interface {
	HasNodeGroupGCP(project, zone, name string) bool
}

// SetInstanceGroupManagers wires the compute service that holds the node pools'
// MIGs. Without it node pools carry no instanceGroupUrls.
func (h *Handler) SetInstanceGroupManagers(reg InstanceGroupManagerRegistrar) { h.migs = reg }

// instanceGroupUrls returns the node pool's instanceGroupUrls, one for each of
// its zones that has the pool's MIG in the wired compute service. A GKE service
// paired with another compute service has none there, so no URL is emitted that
// would not resolve. host is the request scheme+host.
func (h *Handler) instanceGroupUrls(host, project string, np *gkedriver.NodePool) []string {
	if h.migs == nil {
		return nil
	}

	name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)
	zones := np.Zones()
	out := make([]string, 0, len(zones))

	for _, zone := range zones {
		if h.migs.HasNodeGroupGCP(project, zone, name) {
			out = append(out, host+"/compute/v1/projects/"+project+"/zones/"+zone+"/instanceGroupManagers/"+name)
		}
	}

	return out
}

// igmURLsFunc returns a closure that builds a node pool's instanceGroupUrls,
// binding the request host and project. Passed to toClusterResource so each
// embedded node pool carries its backing MIG URL.
func (h *Handler) igmURLsFunc(host, project string) func(np *gkedriver.NodePool) []string {
	return func(np *gkedriver.NodePool) []string {
		return h.instanceGroupUrls(host, project, np)
	}
}

// reqHost returns the scheme://host of the incoming request.
func reqHost(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}
