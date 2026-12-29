package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type modifyClusterInput struct {
	ClusterID            *string `json:"ClusterId"`
	StepConcurrencyLevel *int32  `json:"StepConcurrencyLevel"`
	ExtendedSupport      *bool   `json:"ExtendedSupport"`
}

type modifyClusterOutput struct {
	StepConcurrencyLevel int32 `json:"StepConcurrencyLevel"`
	ExtendedSupport      *bool `json:"ExtendedSupport,omitempty"`
}

// runJobFlow handles RunJobFlow: create a cluster (JobFlow) and return its id + ARN.
func (h *Handler) runJobFlow(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *runJobFlowInput) (any, error) {
		c, err := h.store.RunJobFlow(ctx, in)
		if err != nil {
			return nil, err
		}

		return runJobFlowOutput{JobFlowID: c.ID, ClusterArn: c.ARN}, nil
	})
}

// describeCluster handles DescribeCluster.
func (h *Handler) describeCluster(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *describeClusterInput) (any, error) {
		c, err := h.store.DescribeCluster(ctx, deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		return describeClusterOutput{Cluster: toClusterWire(c)}, nil
	})
}

// listClusters handles ListClusters with ClusterStates/CreatedAfter/CreatedBefore filters.
func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listClustersInput) (any, error) {
		f := clusterFilter{
			States:        stateSet(in.ClusterStates),
			CreatedAfter:  epochToTime(in.CreatedAfter),
			CreatedBefore: epochToTime(in.CreatedBefore),
		}

		clusters, err := h.store.ListClusters(ctx, f)
		if err != nil {
			return nil, err
		}

		items, marker, err := page(clusters, in.Marker, newestFirst, func(c *cluster) string { return c.ID })
		if err != nil {
			return nil, err
		}

		return listClustersOutput{Clusters: clusterSummaries(items), Marker: marker}, nil
	})
}

// terminateJobFlows handles TerminateJobFlows.
func (h *Handler) terminateJobFlows(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *terminateJobFlowsInput) (any, error) {
		if err := h.store.TerminateJobFlows(ctx, in.JobFlowIDs); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// setTerminationProtection handles SetTerminationProtection.
func (h *Handler) setTerminationProtection(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *setTerminationProtectionInput) (any, error) {
		return struct{}{}, h.store.SetTerminationProtection(ctx, in.JobFlowIDs, derefBool(in.TerminationProtected))
	})
}

// setVisibleToAllUsers handles SetVisibleToAllUsers.
func (h *Handler) setVisibleToAllUsers(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *setVisibleToAllUsersInput) (any, error) {
		return struct{}{}, h.store.SetVisibleToAllUsers(ctx, in.JobFlowIDs, derefBool(in.VisibleToAllUsers))
	})
}

// setKeepJobFlowAliveWhenNoSteps handles SetKeepJobFlowAliveWhenNoSteps.
func (h *Handler) setKeepJobFlowAliveWhenNoSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *setKeepJobFlowAliveInput) (any, error) {
		return struct{}{}, h.store.SetKeepJobFlowAliveWhenNoSteps(ctx, in.JobFlowIDs, derefBool(in.KeepJobFlowAliveWhenNoSteps))
	})
}

// setUnhealthyNodeReplacement handles SetUnhealthyNodeReplacement.
func (h *Handler) setUnhealthyNodeReplacement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *setUnhealthyNodeReplacementInput) (any, error) {
		return struct{}{}, h.store.SetUnhealthyNodeReplacement(ctx, in.JobFlowIDs, derefBool(in.UnhealthyNodeReplacement))
	})
}

// modifyCluster handles ModifyCluster.
func (h *Handler) modifyCluster(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *modifyClusterInput) (any, error) {
		c, err := h.store.ModifyCluster(ctx, deref(in.ClusterID), driver.ModifyClusterInput{
			StepConcurrencyLevel: in.StepConcurrencyLevel,
			ExtendedSupport:      in.ExtendedSupport,
		})
		if err != nil {
			return nil, err
		}

		return modifyClusterOutput{StepConcurrencyLevel: c.StepConcurrency, ExtendedSupport: c.ExtendedSupport}, nil
	})
}
