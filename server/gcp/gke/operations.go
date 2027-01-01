package gke

import (
	"encoding/json"
	"net/http"

	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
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

	in := gkedriver.CreateClusterInput{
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
		Locations:             body.Cluster.Locations,
	}

	if nc := body.Cluster.NodeConfig; nc != nil {
		in.NodeConfig = &gkedriver.NodeConfigSpec{
			MachineType:    nc.MachineType,
			DiskSizeGB:     nc.DiskSizeGb,
			OauthScopes:    nc.OauthScopes,
			ImageType:      nc.ImageType,
			Tags:           nc.Tags,
			Metadata:       nc.Metadata,
			ServiceAccount: nc.ServiceAccount,
			Labels:         nc.Labels,
			Extra:          nc.Extra,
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
	if err := h.reconcileClusterMIGs(r.Context(), p.project, p.location, body.Cluster.Name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

// clusterFeaturesFromWire gathers the cluster-level blocks of a create request.
// An Autopilot cluster defaults to the REGULAR channel and the project workload
// pool, as GKE does.
func clusterFeaturesFromWire(c *gkeCluster, project string) *gkedriver.ClusterFeatures {
	f := &gkedriver.ClusterFeatures{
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
			f.ReleaseChannel = &gkedriver.ReleaseChannel{Channel: gkedriver.ChannelRegular}
		}

		if f.WorkloadIdentityConfig == nil {
			f.WorkloadIdentityConfig = &gkedriver.WorkloadIdentityConfig{WorkloadPool: project + ".svc.id.goog"}
		}
	}

	return f
}

func nodePoolSpecFromWire(np *gkeNodePool) gkedriver.NodePoolSpec {
	spec := gkedriver.NodePoolSpec{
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
		spec.NodeConfigExtra = np.Config.Extra
	}

	if np.Autoscaling != nil {
		spec.AutoscalingOn = np.Autoscaling.Enabled
		spec.AutoscalingMin = np.Autoscaling.MinNodeCount
		spec.AutoscalingMax = np.Autoscaling.MaxNodeCount
	}

	if np.Management != nil {
		spec.Management = &gkedriver.NodePoolManagement{
			AutoUpgrade: np.Management.AutoUpgrade,
			AutoRepair:  np.Management.AutoRepair,
		}
	}

	spec.Locations = np.Locations
	spec.UpgradeSettings = np.UpgradeSettings
	spec.NetworkConfig = np.NetworkConfig
	spec.Extra = np.Extra

	if np.MaxPodsConstraint != nil {
		n := int64(np.MaxPodsConstraint.MaxPodsPerNode)
		spec.MaxPodsPerNode = &n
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
	writeJSON(w, http.StatusOK, toClusterResource(c, p.ref(), h.gke.Endpoint(p.location, p.name), h.gke.ClusterCA(), pools, igmFor))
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
		out.Clusters = append(out.Clusters, toClusterResource(&clusters[i], p.ref(), endpoint, h.gke.ClusterCA(), pools, igmFor))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) updateCluster(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body updateClusterReq
	if !decodeJSON(w, r, &body) {
		return
	}

	in := &gkedriver.UpdateClusterInput{}

	if body.Update != nil {
		in.NodeVersion = body.Update.DesiredNodeVersion
		in.NodePoolID = body.Update.DesiredNodePoolID
		in.MasterVersion = body.Update.DesiredMasterVersion
		in.LoggingService = body.Update.DesiredLoggingService
		in.MonitoringService = body.Update.DesiredMonitoringService
		in.ResourceLabels = body.Update.DesiredResourceLabels
		in.Locations = body.Update.DesiredLocations
		in.ReleaseChannel = body.Update.DesiredReleaseChannel
		in.MasterAuthorizedNetworksConfig = body.Update.DesiredMasterAuthorizedNetworksConfig
		in.WorkloadIdentityConfig = body.Update.DesiredWorkloadIdentityConfig
		in.AddonsConfig = body.Update.DesiredAddonsConfig
		in.ControlPlaneEndpointsConfig = body.Update.DesiredControlPlaneEndpointsConfig
		in.Patches = body.Update.Patches
		in.ImageType = body.Update.DesiredImageType
		in.NodeImage = nodeImageConfig(body.Update.DesiredImage, body.Update.DesiredImageProject)

		if a := body.Update.DesiredNodePoolAutoscaling; a != nil {
			in.Autoscaling = &gkedriver.PoolAutoscaling{Enabled: a.Enabled, MinNodeCount: a.MinNodeCount, MaxNodeCount: a.MaxNodeCount}
		}

		if r := body.Update.RemovedPodRanges; r != nil {
			in.RemovePodRanges = r.PodRangeNames
		}
	}

	before := h.poolZones(r.Context(), p)

	op, err := h.gke.UpdateCluster(r.Context(), p.location, p.name, in)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.resyncPoolMIGs(r.Context(), p, before); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

//nolint:gocyclo // single switch over GKE cluster :setX actions; flat dispatch is clearest.
func (h *Handler) clusterAction(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch p.action {
	case actUpdate:
		h.updateCluster(w, r, p)
	case actUpdateMaster:
		h.updateMaster(w, r, p)
	case actSetAddons:
		h.setAddons(w, r, p)
	case actSetLocations:
		h.setLocations(w, r, p)
	case actSetLogging:
		h.setLogging(w, r, p)
	case actSetMonitoring:
		h.setMonitoring(w, r, p)
	case actSetMasterAuth:
		h.setMasterAuth(w, r, p)
	case actSetLegacyAbac:
		h.setLegacyAbac(w, r, p)
	case actSetNetworkPolicy:
		h.setNetworkPolicy(w, r, p)
	case actSetMaintenancePolicy:
		h.setMaintenancePolicy(w, r, p)
	case actSetResourceLabels:
		h.setResourceLabels(w, r, p)
	case actStartIPRotation:
		h.startIPRotation(w, r, p)
	case actCompleteIPRotation:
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) setNetworkPolicy(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setNetworkPolicyReq
	if !decodeJSON(w, r, &body) {
		return
	}

	np := gkedriver.NetworkPolicy{}
	if body.NetworkPolicy != nil {
		np = *body.NetworkPolicy
	}

	op, err := h.gke.SetNetworkPolicy(r.Context(), p.location, p.name, np)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) setMaintenancePolicy(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setMaintenancePolicyReq
	if !decodeJSON(w, r, &body) {
		return
	}

	policy := body.MaintenancePolicy
	if len(policy) == 0 || string(policy) == "null" {
		policy = json.RawMessage(`{}`)
	}

	op, err := h.gke.SetMaintenancePolicy(r.Context(), p.location, p.name, policy)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) updateMaster(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body updateMasterReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.UpdateMaster(r.Context(), p.location, p.name, body.MasterVersion)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) setAddons(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setAddonsReq
	if !decodeJSON(w, r, &body) {
		return
	}

	op, err := h.gke.SetAddons(r.Context(), p.location, p.name, body.AddonsConfig)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) setLocations(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body setLocationsReq
	if !decodeJSON(w, r, &body) {
		return
	}

	before := h.poolZones(r.Context(), p)

	op, err := h.gke.SetLocations(r.Context(), p.location, p.name, body.Locations)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.resyncPoolMIGs(r.Context(), p, before); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) startIPRotation(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.StartIPRotation(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) completeIPRotation(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.CompleteIPRotation(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	if err := h.syncNodePoolMIG(r.Context(), p.project, np); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) getNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	np, err := h.gke.GetNodePool(r.Context(), p.location, p.name, p.subName)
	if err != nil {
		writeErr(w, err)
		return
	}

	igmFor := h.igmURLsFunc(reqHost(r), p.project)
	writeJSON(w, http.StatusOK, toNodePoolResource(np, p.ref(), igmFor(np)))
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
		out.NodePools = append(out.NodePools, toNodePoolResource(&pools[i], p.ref(), igmFor(&pools[i])))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) updateNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	var body updateNodePoolReq
	if !decodeJSON(w, r, &body) {
		return
	}

	in := &gkedriver.UpdateNodePoolInput{
		NodeVersion:     body.NodeVersion,
		MachineType:     body.MachineType,
		ImageType:       body.ImageType,
		DiskSizeGB:      int64(body.DiskSizeGb),
		Locations:       body.Locations,
		UpgradeSettings: body.UpgradeSettings,
		NodeConfigExtra: body.nodeConfigExtra(),
		NodeImage:       body.nodeImage(),
		NetworkConfig:   objectOf(body.raw[nodeNetworkConfigKey]),
		Extra:           body.pick(nodePoolUpdateKeys),
	}

	if body.Labels != nil {
		in.Labels = body.Labels.Labels
		if in.Labels == nil {
			in.Labels = map[string]string{}
		}
	}

	if body.Tags != nil {
		in.Tags = append([]string{}, body.Tags.Tags...)
	}

	before := h.poolZones(r.Context(), p)

	op, err := h.gke.UpdateNodePool(r.Context(), p.location, p.name, p.subName, in)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.resyncPoolMIGs(r.Context(), p, before); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) deleteNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	zones := h.poolZones(r.Context(), p)[p.subName]

	op, err := h.gke.DeleteNodePool(r.Context(), p.location, p.name, p.subName)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.removeNodePoolMIG(r.Context(), p.project, zones, p.location, p.name, p.subName)

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) nodePoolAction(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch p.action {
	case actSetSize:
		h.setNodePoolSize(w, r, p)
	case actSetAutoscaling:
		h.setNodePoolAutoscaling(w, r, p)
	case actSetManagement:
		h.setNodePoolManagement(w, r, p)
	case actRollback:
		h.rollbackNodePool(w, r, p)
	case actUpdate:
		h.updateNodePool(w, r, p)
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
		if serr := h.syncNodePoolMIG(r.Context(), p.project, np); serr != nil {
			writeErr(w, serr)
			return
		}
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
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

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) rollbackNodePool(w http.ResponseWriter, r *http.Request, p *gkePath) {
	op, err := h.gke.RollbackNodePool(r.Context(), p.location, p.name, p.subName)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}
