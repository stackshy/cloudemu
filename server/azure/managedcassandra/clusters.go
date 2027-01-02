package managedcassandra

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mcdriver "github.com/stackshy/cloudemu/v2/services/managedcassandra/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func (*Handler) clusterID(rp *azurearm.ResourcePath, name string) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, name)
}

func (h *Handler) createOrUpdateCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body clusterResource
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := mcdriver.CreateClusterConfig{
		Name:          rp.ResourceName,
		ResourceGroup: rp.ResourceGroup,
		Location:      body.Location,
		Tags:          body.Tags,
	}

	if p := body.Properties; p != nil {
		cfg.CassandraVersion = p.CassandraVersion
		cfg.ClusterNameOverride = p.ClusterNameOverride
		cfg.DelegatedManagementSubnetID = p.DelegatedManagementSubnetID
		cfg.AuthenticationMethod = p.AuthenticationMethod
		cfg.InitialCassandraAdminPassword = p.InitialCassandraAdminPassword
		cfg.HoursBetweenBackups = p.HoursBetweenBackups
		cfg.RepairEnabled = p.RepairEnabled != nil && *p.RepairEnabled
		cfg.CassandraAuditLoggingEnabled = p.CassandraAuditLoggingEnabled != nil && *p.CassandraAuditLoggingEnabled
		cfg.ClientCertificates = pems(p.ClientCertificates)
		cfg.ExternalGossipCertificates = pems(p.ExternalGossipCertificates)
		cfg.ExternalSeedNodes = ipAddrs(p.ExternalSeedNodes)
	}

	c, err := h.db.CreateOrUpdateCluster(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMCluster(c, h.clusterID(rp, c.Name)))
}

func (h *Handler) getCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	c, err := h.db.GetCluster(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMCluster(c, h.clusterID(rp, c.Name)))
}

func (h *Handler) updateCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body clusterResource
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	patch := mcdriver.ClusterPatch{Tags: body.Tags}
	if p := body.Properties; p != nil {
		patch.RepairEnabled = p.RepairEnabled
		patch.AuthenticationMethod = strPtrIfSet(p.AuthenticationMethod)
		patch.ExternalSeedNodes = ipAddrs(p.ExternalSeedNodes)
		patch.ClientCertificates = pems(p.ClientCertificates)

		if p.HoursBetweenBackups > 0 {
			hbb := p.HoursBetweenBackups
			patch.HoursBetweenBackups = &hbb
		}
	}

	c, err := h.db.UpdateCluster(r.Context(), rp.ResourceGroup, rp.ResourceName, patch)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMCluster(c, h.clusterID(rp, c.Name)))
}

func strPtrIfSet(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

func (h *Handler) deleteCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if err := h.db.DeleteCluster(r.Context(), rp.ResourceGroup, rp.ResourceName); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	var (
		clusters []mcdriver.Cluster
		err      error
	)

	if rp.ResourceGroup == "" {
		clusters, err = h.db.ListClustersBySubscription(r.Context())
	} else {
		clusters, err = h.db.ListClustersByResourceGroup(r.Context(), rp.ResourceGroup)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := armList[clusterResource]{Value: make([]clusterResource, 0, len(clusters))}

	for i := range clusters {
		rg := clusters[i].ResourceGroup
		id := azurearm.BuildResourceID(rp.Subscription, rg, providerName, resourceType, clusters[i].Name)
		out.Value = append(out.Value, toARMCluster(&clusters[i], id))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (*Handler) postClusterAction(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	action func(context.Context, string, string) (*mcdriver.Cluster, error),
) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	if _, err := action(r.Context(), rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// deallocate/start are long-running actions with no result body; reply
	// 202 + Azure-AsyncOperation so the SDK poller reads terminal status from
	// the operationStatuses URL.
	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) invokeCommand(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body commandPostBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if _, err := h.db.InvokeCommand(r.Context(), rp.ResourceGroup, rp.ResourceName, body.Command, body.Host); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// InvokeCommand is long-running: the poll of the Location URL returns the
	// output.
	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) clusterStatus(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	status, err := h.db.ClusterStatus(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := clusterStatus{ReaperStatus: &reaperStatus{Healthy: boolPtr(status.ReaperStatus)}}

	byDC := map[string]int{}

	for i := range status.Nodes {
		n := &status.Nodes[i]

		idx, ok := byDC[n.DataCenter]
		if !ok {
			idx = len(out.DataCenters)
			byDC[n.DataCenter] = idx

			out.DataCenters = append(out.DataCenters, statusDataCenter{Name: n.DataCenter})
		}

		out.DataCenters[idx].Nodes = append(out.DataCenters[idx].Nodes, statusNode{
			Address: n.Address, State: n.State, Rack: n.Rack, Load: n.Load,
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// OperationResults renders the results of managed Cassandra operations.
type OperationResults struct{}

// RenderOperationResult returns the output of an invoked command, the only
// operation with a result.
func (OperationResults) RenderOperationResult(op *opdriver.Operation) (json.RawMessage, error) {
	if op.Result == nil {
		return nil, nil
	}

	var out string
	if err := json.Unmarshal(op.Result, &out); err != nil {
		return nil, err
	}

	return json.Marshal(commandOutput{CommandOutput: out})
}
