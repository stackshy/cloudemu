package gke

import (
	"context"
	"hash/fnv"
	"net/http"
	"strconv"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

// InstanceGroupManagerRegistrar is the compute-side capability the GKE handler
// uses to keep a backing managed instance group (MIG) in sync with each node
// pool's node count. The GCE Mock satisfies it; wiring is optional, so a GKE
// server with no compute driver simply emits no instanceGroupUrls.
//
// This closes the cross-service gap that made google_container_node_pool's
// node_count drift 0→N forever: the Terraform google provider derives node_count
// by summing the targetSize of the MIGs a node pool's instanceGroupUrls point
// at (via compute instanceGroupManagers.list). With no MIG behind the pool, that
// sum was always 0.
type InstanceGroupManagerRegistrar interface {
	UpsertInstanceGroupManagerGCP(ctx context.Context, igm computedriver.GCPInstanceGroupManager) error
	DeleteInstanceGroupManagerGCP(ctx context.Context, project, zone, name string) error
}

// SetInstanceGroupManagers wires the compute-side MIG registrar. Called from the
// GCP server factory with the GCE Mock so node-pool lifecycle keeps its backing
// MIG's targetSize current.
func (h *Handler) SetInstanceGroupManagers(reg InstanceGroupManagerRegistrar) { h.migs = reg }

// migName derives the stable backing-MIG name for a node pool. Real GKE names
// it "gke-<cluster>-<pool>-<hash>-grp"; the emulator uses a deterministic hash of
// the pool's identity so the same pool always maps to the same MIG across reads.
func migName(location, cluster, pool string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(location + "/" + cluster + "/" + pool))

	return "gke-" + cluster + "-" + pool + "-" + strconv.FormatUint(uint64(h.Sum32()), 16) + "-grp"
}

// syncNodePoolMIG upserts the node pool's backing MIG in each zone the pool runs
// in, every one with targetSize equal to the pool's node count (GKE's node count
// is per zone). A no-op when no compute registrar is wired. project is the
// project the request addressed.
func (h *Handler) syncNodePoolMIG(ctx context.Context, project string, np *gkedriver.NodePool) error {
	if h.migs == nil || np == nil {
		return nil
	}

	name := migName(np.Location, np.ClusterName, np.Name)

	for _, zone := range np.Zones() {
		err := h.migs.UpsertInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
			Project:          project,
			Name:             name,
			Zone:             zone,
			TargetSize:       int(np.NodeCount),
			BaseInstanceName: "gke-" + np.ClusterName + "-" + np.Name,
		})
		if err != nil {
			return err
		}
	}

	return nil
}

// removeNodePoolMIG deletes a node pool's backing MIG from each of zones. A
// no-op when no registrar is wired.
func (h *Handler) removeNodePoolMIG(ctx context.Context, project string, zones []string, location, cluster, pool string) {
	if h.migs == nil {
		return
	}

	for _, zone := range zones {
		_ = h.migs.DeleteInstanceGroupManagerGCP(ctx, project, zone, migName(location, cluster, pool))
	}
}

// reconcileClusterMIGs upserts a backing MIG for every node pool in a cluster.
// Used after cluster creation, which materializes the default (and any
// caller-specified) node pools in one call.
func (h *Handler) reconcileClusterMIGs(ctx context.Context, project, location, cluster string) error {
	if h.migs == nil {
		return nil
	}

	pools, err := h.gke.ListNodePools(ctx, location, cluster)
	if err != nil {
		return err
	}

	for i := range pools {
		if err := h.syncNodePoolMIG(ctx, project, &pools[i]); err != nil {
			return err
		}
	}

	return nil
}

// removeClusterMIGs deletes the backing MIGs of every node pool in a cluster.
// Called before the cluster (and its pools) are torn down.
func (h *Handler) removeClusterMIGs(ctx context.Context, project, location, cluster string) {
	if h.migs == nil {
		return
	}

	pools, err := h.gke.ListNodePools(ctx, location, cluster)
	if err != nil {
		return
	}

	for i := range pools {
		h.removeNodePoolMIG(ctx, project, pools[i].Zones(), pools[i].Location, pools[i].ClusterName, pools[i].Name)
	}
}

// poolZones records, per node pool of the addressed cluster, the zones its MIGs
// live in, so a later location change can drop the ones that went away.
func (h *Handler) poolZones(ctx context.Context, p *gkePath) map[string][]string {
	if h.migs == nil {
		return nil
	}

	pools, err := h.gke.ListNodePools(ctx, p.location, p.name)
	if err != nil {
		return nil
	}

	out := make(map[string][]string, len(pools))
	for i := range pools {
		out[pools[i].Name] = pools[i].Zones()
	}

	return out
}

// resyncPoolMIGs brings the cluster's MIGs in line with its pools after a change
// that may have moved them: zones that left are deleted, current ones upserted.
func (h *Handler) resyncPoolMIGs(ctx context.Context, p *gkePath, before map[string][]string) error {
	if h.migs == nil {
		return nil
	}

	pools, err := h.gke.ListNodePools(ctx, p.location, p.name)
	if err != nil {
		return err
	}

	for i := range pools {
		now := map[string]bool{}
		for _, z := range pools[i].Zones() {
			now[z] = true
		}

		var gone []string

		for _, z := range before[pools[i].Name] {
			if !now[z] {
				gone = append(gone, z)
			}
		}

		h.removeNodePoolMIG(ctx, p.project, gone, pools[i].Location, pools[i].ClusterName, pools[i].Name)

		if err := h.syncNodePoolMIG(ctx, p.project, &pools[i]); err != nil {
			return err
		}
	}

	return nil
}

// instanceGroupUrls returns the node pool's instanceGroupUrls, one per zone,
// each pointing at the pool's backing zonal MIG. Terraform reads node_count off
// the targetSize of the MIGs these URLs resolve to. Empty when no compute
// registrar is wired (so no MIG exists to resolve). host is the request
// scheme+host; the host prefix is irrelevant to the provider's regex match (it
// keys on the projects/.../instanceGroupManagers/<name> substring), but a real
// absolute URL is emitted for fidelity.
func (h *Handler) instanceGroupUrls(host, project string, np *gkedriver.NodePool) []string {
	if h.migs == nil {
		return nil
	}

	name := migName(np.Location, np.ClusterName, np.Name)
	zones := np.Zones()
	out := make([]string, 0, len(zones))

	for _, zone := range zones {
		out = append(out, host+"/compute/v1/projects/"+project+"/zones/"+zone+"/instanceGroupManagers/"+name)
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
