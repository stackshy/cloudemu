package emr

import (
	"context"
	"net/http"
	"time"
)

// runJobFlow handles RunJobFlow: create a cluster (JobFlow) and return its id + ARN.
func (h *Handler) runJobFlow(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *runJobFlowInput) (any, error) {
		c, err := h.store.RunJobFlow(in)
		if err != nil {
			return nil, err
		}

		return runJobFlowOutput{JobFlowID: c.ID, ClusterArn: c.ARN}, nil
	})
}

// describeCluster handles DescribeCluster.
func (h *Handler) describeCluster(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *describeClusterInput) (any, error) {
		c, err := h.store.DescribeCluster(deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		return describeClusterOutput{Cluster: toClusterWire(c)}, nil
	})
}

// listClusters handles ListClusters with ClusterStates/CreatedAfter/CreatedBefore filters.
func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *listClustersInput) (any, error) {
		f := clusterFilter{
			States:        stateSet(in.ClusterStates),
			CreatedAfter:  epochToTime(in.CreatedAfter),
			CreatedBefore: epochToTime(in.CreatedBefore),
		}

		return listClustersOutput{Clusters: clusterSummaries(h.store.ListClusters(f))}, nil
	})
}

// terminateJobFlows handles TerminateJobFlows.
func (h *Handler) terminateJobFlows(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *terminateJobFlowsInput) (any, error) {
		if err := h.store.Terminate(in.JobFlowIDs); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// addJobFlowSteps handles AddJobFlowSteps.
func (h *Handler) addJobFlowSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *addJobFlowStepsInput) (any, error) {
		ids, err := h.store.AddSteps(deref(in.JobFlowID), in.Steps)
		if err != nil {
			return nil, err
		}

		return addJobFlowStepsOutput{StepIDs: ids}, nil
	})
}

// listSteps handles ListSteps with StepStates/StepIds filters.
func (h *Handler) listSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *listStepsInput) (any, error) {
		f := stepFilter{States: stateSet(in.StepStates), IDs: stateSet(in.StepIDs)}

		steps, err := h.store.ListSteps(deref(in.ClusterID), f)
		if err != nil {
			return nil, err
		}

		return listStepsOutput{Steps: stepSummaries(steps)}, nil
	})
}

// describeStep handles DescribeStep.
func (h *Handler) describeStep(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *describeStepInput) (any, error) {
		st, err := h.store.DescribeStep(deref(in.ClusterID), deref(in.StepID))
		if err != nil {
			return nil, err
		}

		return describeStepOutput{Step: toStepWire(st)}, nil
	})
}

// cancelSteps handles CancelSteps.
func (h *Handler) cancelSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *cancelStepsInput) (any, error) {
		info, err := h.store.CancelSteps(deref(in.ClusterID), in.StepIDs)
		if err != nil {
			return nil, err
		}

		return cancelStepsOutput{CancelStepsInfoList: info}, nil
	})
}

// addInstanceGroups handles AddInstanceGroups.
func (h *Handler) addInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *addInstanceGroupsInput) (any, error) {
		c, ids, err := h.store.AddInstanceGroups(deref(in.JobFlowID), in.InstanceGroups)
		if err != nil {
			return nil, err
		}

		return addInstanceGroupsOutput{ClusterArn: c.ARN, JobFlowID: c.ID, InstanceGroupIDs: ids}, nil
	})
}

// modifyInstanceGroups handles ModifyInstanceGroups.
func (h *Handler) modifyInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *modifyInstanceGroupsInput) (any, error) {
		if err := h.store.ModifyInstanceGroups(in.InstanceGroups); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// listInstanceGroups handles ListInstanceGroups.
func (h *Handler) listInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *listInstanceGroupsInput) (any, error) {
		groups, err := h.store.ListInstanceGroups(deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		return listInstanceGroupsOutput{InstanceGroups: groupViews(groups)}, nil
	})
}

// listInstances handles ListInstances with group id/type and state filters.
func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *listInstancesInput) (any, error) {
		f := instanceFilter{
			GroupID:    deref(in.InstanceGroupID),
			GroupTypes: stateSet(in.InstanceGroupTypes),
			States:     stateSet(in.InstanceStates),
		}

		insts, err := h.store.ListInstances(deref(in.ClusterID), f)
		if err != nil {
			return nil, err
		}

		return listInstancesOutput{Instances: instanceViews(insts)}, nil
	})
}

// listBootstrapActions handles ListBootstrapActions.
func (h *Handler) listBootstrapActions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *listBootstrapActionsInput) (any, error) {
		actions, err := h.store.ListBootstrapActions(deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		return listBootstrapActionsOutput{BootstrapActions: bootstrapViews(actions)}, nil
	})
}

// stateSet turns a list of filter values into a lookup set, or nil when empty.
func stateSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}

	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}

	return set
}

// epochToTime converts an epoch-seconds filter value to a time, or nil.
func epochToTime(secs *float64) *time.Time {
	if secs == nil {
		return nil
	}

	t := time.Unix(0, int64(*secs*float64(time.Second))).UTC()

	return &t
}

// setTerminationProtection handles SetTerminationProtection.
func (h *Handler) setTerminationProtection(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *setTerminationProtectionInput) (any, error) {
		v := derefBool(in.TerminationProtected)

		return struct{}{}, h.store.SetClusterFlag(in.JobFlowIDs, ClusterFlags{TerminationProtected: &v})
	})
}

// setVisibleToAllUsers handles SetVisibleToAllUsers.
func (h *Handler) setVisibleToAllUsers(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *setVisibleToAllUsersInput) (any, error) {
		v := derefBool(in.VisibleToAllUsers)

		return struct{}{}, h.store.SetClusterFlag(in.JobFlowIDs, ClusterFlags{VisibleToAll: &v})
	})
}

// setKeepJobFlowAliveWhenNoSteps handles SetKeepJobFlowAliveWhenNoSteps.
func (h *Handler) setKeepJobFlowAliveWhenNoSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *setKeepJobFlowAliveInput) (any, error) {
		v := derefBool(in.KeepJobFlowAliveWhenNoSteps)

		return struct{}{}, h.store.SetClusterFlag(in.JobFlowIDs, ClusterFlags{KeepAlive: &v})
	})
}

// setUnhealthyNodeReplacement handles SetUnhealthyNodeReplacement.
func (h *Handler) setUnhealthyNodeReplacement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *setUnhealthyNodeReplacementInput) (any, error) {
		v := derefBool(in.UnhealthyNodeReplacement)

		return struct{}{}, h.store.SetClusterFlag(in.JobFlowIDs, ClusterFlags{UnhealthyNodeReplacement: &v})
	})
}
