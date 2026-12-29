package emr

import (
	"context"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// maxListStepIDs is how many step ids ListSteps accepts as a filter.
const maxListStepIDs = 10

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

// addJobFlowSteps handles AddJobFlowSteps.
func (h *Handler) addJobFlowSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *addJobFlowStepsInput) (any, error) {
		for i := range in.Steps {
			in.Steps[i].ExecutionRoleArn = deref(in.ExecutionRoleArn)
		}

		ids, err := h.store.AddJobFlowSteps(ctx, deref(in.JobFlowID), in.Steps)
		if err != nil {
			return nil, err
		}

		return addJobFlowStepsOutput{StepIDs: ids}, nil
	})
}

// listSteps handles ListSteps with StepStates/StepIds filters.
func (h *Handler) listSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listStepsInput) (any, error) {
		if len(in.StepIDs) > maxListStepIDs {
			return nil, cerrors.NewReasonf(cerrors.InvalidArgument, driver.ExValidation,
				"ListSteps accepts at most %d step ids.", maxListStepIDs)
		}

		f := stepFilter{States: stateSet(in.StepStates), IDs: stateSet(in.StepIDs)}

		steps, err := h.store.ListSteps(ctx, deref(in.ClusterID), f)
		if err != nil {
			return nil, err
		}

		items, marker, err := page(steps, in.Marker, newestFirst, func(st *step) string { return st.ID })
		if err != nil {
			return nil, err
		}

		return listStepsOutput{Steps: stepSummaries(items), Marker: marker}, nil
	})
}

// describeStep handles DescribeStep.
func (h *Handler) describeStep(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *describeStepInput) (any, error) {
		st, err := h.store.DescribeStep(ctx, deref(in.ClusterID), deref(in.StepID))
		if err != nil {
			return nil, err
		}

		return describeStepOutput{Step: toStepWire(st)}, nil
	})
}

// cancelSteps handles CancelSteps.
func (h *Handler) cancelSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *cancelStepsInput) (any, error) {
		// Both options end the same way here: a canceled step runs no process to
		// interrupt or kill.
		switch in.StepCancellationOption {
		case "", "SEND_INTERRUPT", "TERMINATE_PROCESS":
		default:
			return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ExValidation,
				"StepCancellationOption must be SEND_INTERRUPT or TERMINATE_PROCESS.")
		}

		info, err := h.store.CancelSteps(ctx, deref(in.ClusterID), in.StepIDs)
		if err != nil {
			return nil, err
		}

		return cancelStepsOutput{CancelStepsInfoList: info}, nil
	})
}

// addInstanceGroups handles AddInstanceGroups.
func (h *Handler) addInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *addInstanceGroupsInput) (any, error) {
		c, ids, err := h.store.AddInstanceGroups(ctx, deref(in.JobFlowID), in.InstanceGroups)
		if err != nil {
			return nil, err
		}

		return addInstanceGroupsOutput{ClusterArn: c.ARN, JobFlowID: c.ID, InstanceGroupIDs: ids}, nil
	})
}

// modifyInstanceGroups handles ModifyInstanceGroups.
func (h *Handler) modifyInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *modifyInstanceGroupsInput) (any, error) {
		if err := h.store.ModifyInstanceGroups(ctx, in.InstanceGroups); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// listInstanceGroups handles ListInstanceGroups.
func (h *Handler) listInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listInstanceGroupsInput) (any, error) {
		groups, err := h.store.ListInstanceGroups(ctx, deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		items, marker, err := page(groups, in.Marker, listOrder, func(g *instanceGroup) string { return g.ID })
		if err != nil {
			return nil, err
		}

		return listInstanceGroupsOutput{InstanceGroups: groupViews(items), Marker: marker}, nil
	})
}

// listInstances handles ListInstances with group id/type and state filters.
func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listInstancesInput) (any, error) {
		f := instanceFilter{
			GroupID:    deref(in.InstanceGroupID),
			GroupTypes: stateSet(in.InstanceGroupTypes),
			States:     stateSet(in.InstanceStates),
			FleetID:    deref(in.InstanceFleetID),
			FleetType:  in.InstanceFleetType,
		}

		insts, err := h.store.ListInstances(ctx, deref(in.ClusterID), f)
		if err != nil {
			return nil, err
		}

		items, marker, err := pageOf(insts, in.Marker, instancesPageSize, listOrder, func(i *instance) string { return i.ID })
		if err != nil {
			return nil, err
		}

		return listInstancesOutput{Instances: instanceViews(items), Marker: marker}, nil
	})
}

// listBootstrapActions handles ListBootstrapActions.
func (h *Handler) listBootstrapActions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listBootstrapActionsInput) (any, error) {
		actions, err := h.store.ListBootstrapActions(ctx, deref(in.ClusterID))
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
