package gke

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/providers/gcp/gke"
)

func (h *Handler) createCluster(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body createClusterReq
	if !decodeJSON(w, r, &body) {
		return
	}

	if body.Cluster == nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "cluster body required")
		return
	}

	if h.sharedCreateConflict(w, r, p, body.Cluster.Name) {
		return
	}

	in := gke.CreateClusterInput{
		InitialClusterVersion: body.Cluster.InitialClusterVersion,
		Features:              clusterFeaturesFromWire(body.Cluster, p.project),
		Name:                  body.Cluster.Name,
		Location:              p.location,
		Description:           body.Cluster.Description,
		Network:               body.Cluster.Network,
		Subnetwork:            body.Cluster.Subnetwork,
		InitialNodeCount:      body.Cluster.InitialNodeCount,
		LoggingService:        body.Cluster.LoggingService,
		MonitoringService:     body.Cluster.MonitoringService,
		ResourceLabels:        body.Cluster.ResourceLabels,
	}

	if nc := body.Cluster.NodeConfig; nc != nil {
		in.NodeConfig = &gke.NodeConfigSpec{
			MachineType:    nc.MachineType,
			DiskSizeGB:     nc.DiskSizeGb,
			OauthScopes:    nc.OauthScopes,
			ImageType:      nc.ImageType,
			Tags:           nc.Tags,
			Metadata:       nc.Metadata,
			ServiceAccount: nc.ServiceAccount,
			Labels:         nc.Labels,
		}
	}

	for i := range body.Cluster.NodePools {
		in.NodePools = append(in.NodePools, nodePoolSpecFromWire(&body.Cluster.NodePools[i]))
	}

	_, op, err := h.gke.CreateCluster(r.Context(), &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	// Register a backing MIG for every node pool the cluster materialized (the
	// default pool plus any caller-specified pools), so their node counts read
	// back through compute instanceGroupManagers.
	h.reconcileClusterMIGs(r.Context(), p.project, p.location, body.Cluster.Name)

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

// clusterFeaturesFromWire gathers the cluster-level blocks of a create request.
// An Autopilot cluster defaults to the REGULAR channel and the project workload
// pool, as GKE does.
func clusterFeaturesFromWire(c *gkeCluster, project string) *gke.ClusterFeatures {
	f := &gke.ClusterFeatures{
		IPAllocationPolicy:             c.IPAllocationPolicy,
		PrivateClusterConfig:           c.PrivateClusterConfig,
		ReleaseChannel:                 c.ReleaseChannel,
		WorkloadIdentityConfig:         c.WorkloadIdentityConfig,
		Autopilot:                      c.Autopilot,
		MasterAuthorizedNetworksConfig: c.MasterAuthorizedNetworksConfig,
		AddonsConfig:                   c.AddonsConfig,
		Extra:                          c.Extra,
	}

	if c.NetworkConfig != nil {
		f.NetworkConfig = c.NetworkConfig.Extra
	}

	if c.Autopilot != nil && c.Autopilot.Enabled {
		if f.ReleaseChannel == nil {
			f.ReleaseChannel = &gke.ReleaseChannel{Channel: gke.ChannelRegular}
		}

		if f.WorkloadIdentityConfig == nil {
			f.WorkloadIdentityConfig = &gke.WorkloadIdentityConfig{WorkloadPool: project + ".svc.id.goog"}
		}
	}

	return f
}

func nodePoolSpecFromWire(np *gkeNodePool) gke.NodePoolSpec {
	spec := gke.NodePoolSpec{
		Name:             np.Name,
		InitialNodeCount: np.InitialNodeCount,
		Version:          np.Version,
	}

	if np.Config != nil {
		spec.MachineType = np.Config.MachineType
		spec.DiskSizeGB = np.Config.DiskSizeGb
		spec.OauthScopes = np.Config.OauthScopes
		spec.ImageType = np.Config.ImageType
		spec.Tags = np.Config.Tags
		spec.Metadata = np.Config.Metadata
		spec.ServiceAccount = np.Config.ServiceAccount
		spec.Labels = np.Config.Labels
	}

	if np.Autoscaling != nil {
		spec.AutoscalingOn = np.Autoscaling.Enabled
		spec.AutoscalingMin = np.Autoscaling.MinNodeCount
		spec.AutoscalingMax = np.Autoscaling.MaxNodeCount
	}

	if np.Management != nil {
		spec.Management = &gke.NodePoolManagement{
			AutoUpgrade: np.Management.AutoUpgrade,
			AutoRepair:  np.Management.AutoRepair,
		}
	}

	return spec
}

func (h *Handler) getCluster(w http.ResponseWriter, r *http.Request, p *gkePath) {
	c, err := h.gke.GetCluster(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	pools, _ := h.gke.ListNodePools(r.Context(), p.location, p.name)

	igmFor := h.igmURLsFunc(reqHost(r), p.project)
	writeJSON(w, http.StatusOK, toClusterResource(c, p.project, h.gke.Endpoint(p.location, p.name), pools, igmFor))
}

func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request, p *gkePath) {
	clusters, err := h.gke.ListClusters(r.Context(), p.location)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listClustersResp{Clusters: make([]gkeCluster, 0, len(clusters))}
	igmFor := h.igmURLsFunc(reqHost(r), p.project)

	for i := range clusters {
		pools, _ := h.gke.ListNodePools(r.Context(), clusters[i].Location, clusters[i].Name)
		endpoint := h.gke.Endpoint(clusters[i].Location, clusters[i].Name)
		out.Clusters = append(out.Clusters, toClusterResource(&clusters[i], p.project, endpoint, pools, igmFor))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) updateCluster(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body updateClusterReq
	if !decodeJSON(w, r, &body) {
		return
	}

	in := gke.UpdateClusterInput{}

	if body.Update != nil {
		in.NodeVersion = body.Update.DesiredNodeVersion
		in.NodePoolID = body.Update.DesiredNodePoolID
		in.MasterVersion = body.Update.DesiredMasterVersion
		in.LoggingService = body.Update.DesiredLoggingService
		in.MonitoringService = body.Update.DesiredMonitoringService
		in.ResourceLabels = body.Update.DesiredResourceLabels
		in.ReleaseChannel = body.Update.DesiredReleaseChannel
		in.MasterAuthorizedNetworksConfig = body.Update.DesiredMasterAuthorizedNetworksConfig
		in.WorkloadIdentityConfig = body.Update.DesiredWorkloadIdentityConfig
		in.AddonsConfig = body.Update.DesiredAddonsConfig
		in.ControlPlaneEndpointsConfig = body.Update.DesiredControlPlaneEndpointsConfig
	}

	op, err := h.gke.UpdateCluster(r.Context(), p.location, p.name, in)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) deleteCluster(w http.ResponseWriter, r *http.Request, p *gkePath) {
	// Remove the pools' backing MIGs before the cluster (and its pools) are torn
	// down, while the pools are still enumerable.
	h.removeClusterMIGs(r.Context(), p.project, p.location, p.name)

	op, err := h.gke.DeleteCluster(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

//nolint:gocyclo // single switch over GKE cluster :setX actions; flat dispatch is clearest.
func (h *Handler) clusterAction(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch p.action {
	case "setLogging":
		h.setLogging(w, r, p)
	case "setMonitoring":
		h.setMonitoring(w, r, p)
	case "setMasterAuth":
		h.setMasterAuth(w, r, p)
	case "setLegacyAbac":
		h.setLegacyAbac(w, r, p)
	case "setNetworkPolicy":
		h.setNetworkPolicy(w, r, p)
	case "setMaintenancePolicy":
		h.setMaintenancePolicy(w, r, p)
	case "setResourceLabels":
		h.setResourceLabels(w, r, p)
	case "startIpRotation":
		h.startIPRotation(w, r, p)
	case "completeIpRotation":
		h.completeIPRotation(w, r, p)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported action: "+p.action)
	}
}

func (h *Handler) setLogging(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setLoggingReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.SetClusterLogging(r.Context(), p.location, p.name, body.LoggingService)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setMonitoring(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setMonitoringReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.SetClusterMonitoring(r.Context(), p.location, p.name, body.MonitoringService)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setMasterAuth(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setMasterAuthReq
	if !decodeJSON(w, r, &body) {
		return
	}

	username := ""
	if body.Update != nil {
		username = body.Update.Username
	}

	op, err := h.gke.SetMasterAuth(r.Context(), p.location, p.name, username)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setLegacyAbac(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setLegacyAbacReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.SetLegacyAbac(r.Context(), p.location, p.name, body.Enabled)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setNetworkPolicy(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setNetworkPolicyReq
	if !decodeJSON(w, r, &body) {
		return
	}

	enabled := false
	if body.NetworkPolicy != nil {
		enabled = body.NetworkPolicy.Enabled
	}

	op, err := h.gke.SetNetworkPolicy(r.Context(), p.location, p.name, enabled)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setMaintenancePolicy(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setMaintenancePolicyReq
	if !decodeJSON(w, r, &body) {
		return
	}

	window := ""
	if body.MaintenancePolicy != nil &&
		body.MaintenancePolicy.Window != nil &&
		body.MaintenancePolicy.Window.DailyMaintenanceWindow != nil {
		window = body.MaintenancePolicy.Window.DailyMaintenanceWindow.StartTime
	}

	op, err := h.gke.SetMaintenancePolicy(r.Context(), p.location, p.name, window)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setResourceLabels(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setLabelsReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.SetResourceLabels(r.Context(), p.location, p.name, body.ResourceLabels, body.LabelFingerprint)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) startIPRotation(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.StartIPRotation(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) completeIPRotation(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.CompleteIPRotation(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

// node-pool routes

func (h *Handler) createNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body createNodePoolReq
	if !decodeJSON(w, r, &body) {
		return
	}

	if body.NodePool == nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "nodePool body required")
		return
	}

	spec := nodePoolSpecFromWire(body.NodePool)

	np, op, err := h.gke.CreateNodePool(r.Context(), p.location, p.name, &spec)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.syncNodePoolMIG(p.project, np)

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) getNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	np, err := h.gke.GetNodePool(r.Context(), p.location, p.name, p.subName)
	if err != nil {
		writeErr(w, err)
		return
	}

	igmFor := h.igmURLsFunc(reqHost(r), p.project)
	writeJSON(w, http.StatusOK, toNodePoolResource(np, p.project, igmFor(np)))
}

func (h *Handler) listNodePools(w http.ResponseWriter, r *http.Request, p *gkePath) {
	pools, err := h.gke.ListNodePools(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	igmFor := h.igmURLsFunc(reqHost(r), p.project)
	out := listNodePoolsResp{NodePools: make([]gkeNodePool, 0, len(pools))}

	for i := range pools {
		out.NodePools = append(out.NodePools, toNodePoolResource(&pools[i], p.project, igmFor(&pools[i])))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) updateNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body updateNodePoolReq
	if !decodeJSON(w, r, &body) {
		return
	}

	in := gke.UpdateNodePoolInput{
		NodeVersion: body.NodeVersion,
		MachineType: body.MachineType,
		DiskSizeGB:  body.DiskSizeGb,
	}

	op, err := h.gke.UpdateNodePool(r.Context(), p.location, p.name, p.subName, in)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) deleteNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.DeleteNodePool(r.Context(), p.location, p.name, p.subName)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.removeNodePoolMIG(p.project, p.location, p.name, p.subName)

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) nodePoolAction(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch p.action {
	case "setSize":
		h.setNodePoolSize(w, r, p)
	case "setAutoscaling":
		h.setNodePoolAutoscaling(w, r, p)
	case "setManagement":
		h.setNodePoolManagement(w, r, p)
	case "rollback":
		h.rollbackNodePool(w, r, p)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported node-pool action: "+p.action)
	}
}

func (h *Handler) setNodePoolSize(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setNodePoolSizeReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.SetNodePoolSize(r.Context(), p.location, p.name, p.subName, body.NodeCount)
	if err != nil {
		writeErr(w, err)
		return
	}

	if np, gerr := h.gke.GetNodePool(r.Context(), p.location, p.name, p.subName); gerr == nil {
		h.syncNodePoolMIG(p.project, np)
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setNodePoolAutoscaling(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setNodePoolAutoscalingReq
	if !decodeJSON(w, r, &body) {
		return
	}

	on, minN, maxN := false, int64(0), int64(0)
	if body.Autoscaling != nil {
		on = body.Autoscaling.Enabled
		minN = body.Autoscaling.MinNodeCount
		maxN = body.Autoscaling.MaxNodeCount
	}

	op, err := h.gke.SetNodePoolAutoscaling(r.Context(), p.location, p.name, p.subName, on, minN, maxN)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) setNodePoolManagement(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setNodePoolManagementReq
	if !decodeJSON(w, r, &body) {
		return
	}

	autoUpgrade, autoRepair := false, false
	if body.Management != nil {
		autoUpgrade = body.Management.AutoUpgrade
		autoRepair = body.Management.AutoRepair
	}

	op, err := h.gke.SetNodePoolManagement(r.Context(), p.location, p.name, p.subName, autoUpgrade, autoRepair)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}

func (h *Handler) rollbackNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.RollbackNodePool(r.Context(), p.location, p.name, p.subName)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.project))
}
